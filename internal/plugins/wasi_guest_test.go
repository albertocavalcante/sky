package plugins

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// wasiOpenProbe builds a tiny WASI guest that calls path_open on preopen 3
// and writes the raw four-byte errno to stdout. When requesting write access,
// it also attempts a real fd_write if path_open succeeds. It needs no compiler.
func wasiOpenProbe(path string, rights byte) []byte {
	u := func(n int) []byte {
		var out []byte
		for {
			b := byte(n & 0x7f)
			n >>= 7
			if n != 0 {
				b |= 0x80
			}
			out = append(out, b)
			if n == 0 {
				return out
			}
		}
	}
	str := func(s string) []byte { return append(u(len(s)), []byte(s)...) }
	section := func(id byte, data []byte) []byte { return append(append([]byte{id}, u(len(data))...), data...) }
	vec := func(items ...[]byte) []byte {
		out := u(len(items))
		for _, item := range items {
			out = append(out, item...)
		}
		return out
	}
	name := func(s string) []byte { return str(s) }
	// Types: path_open, fd_write, and _start respectively.
	types := vec([]byte{0x60, 9, 0x7f, 0x7f, 0x7f, 0x7f, 0x7f, 0x7e, 0x7e, 0x7f, 0x7f, 1, 0x7f}, []byte{0x60, 4, 0x7f, 0x7f, 0x7f, 0x7f, 1, 0x7f}, []byte{0x60, 0, 0})
	imp := func(field string, typ byte) []byte {
		b := name("wasi_snapshot_preview1")
		b = append(b, name(field)...)
		return append(b, 0, typ)
	}
	imports := vec(imp("path_open", 0), imp("fd_write", 1), imp("fd_read", 1))
	exports := vec(append(append(name("memory"), 2), 0), append(append(name("_start"), 0), 3))
	// All integer constants below are less than 64, the single-byte signed range.
	c := func(n byte) []byte { return []byte{0x41, n} }
	var code []byte
	add := func(b ...byte) { code = append(code, b...) }
	add(c(32)...)
	add(c(3)...)
	add(c(0)...)
	add(c(0)...)
	add(c(byte(len(path)))...)
	add(c(0)...)
	// Signed LEB128 needs a continuation byte for 64.
	if rights == 64 {
		add(0x42, 0xc0, 0x00)
	} else {
		add(0x42, rights)
	}
	add(0x42, 0, 0x41, 0, 0x41, 40, 0x10, 0) // inheriting rights, fdflags, output fd, call
	add(0x36, 2, 0)                          // store errno at 32
	add(c(1)...)
	add(c(48)...)
	add(c(1)...)
	add(c(60)...)
	add(0x10, 1, 0x1a) // write errno
	add(c(32)...)
	add(0x28, 2, 0, 0x45, 0x04, 0x40) // if errno == 0
	if rights == 64 {
		add(c(32)...) // store fd_write errno in the result buffer
	}
	add(c(40)...)
	add(0x28, 2, 0) // opened fd
	add(c(48)...)
	add(c(1)...)
	add(c(60)...)
	if rights == 64 {
		add(0x10, 1, 0x36, 2, 0) // real fd_write, store errno at 32
	} else {
		add(0x10, 2, 0x1a) // fd_read into buffer at 32
	}
	add(c(1)...)
	add(c(48)...)
	add(c(1)...)
	add(c(60)...)
	add(0x10, 1, 0x1a, 0x0b, 0x0b) // write four bytes, end if and function
	body := append([]byte{0}, code...)
	// Data: path at 0; iovec at 48 = {buf:32, len:4}.
	segment := func(offset byte, data []byte) []byte {
		b := []byte{0, 0x41, offset, 0x0b}
		b = append(b, u(len(data))...)
		return append(b, data...)
	}
	data := vec(segment(0, []byte(path)), segment(48, []byte{32, 0, 0, 0, 4, 0, 0, 0}))
	module := []byte{0, 0x61, 0x73, 0x6d, 1, 0, 0, 0}
	for _, s := range [][]byte{section(1, types), section(2, imports), section(3, vec([]byte{2})), section(5, vec([]byte{0, 1})), section(7, exports), section(10, vec(append(u(len(body)), body...))), section(11, data)} {
		module = append(module, s...)
	}
	return module
}

func TestWASIGuestMountCapabilities(t *testing.T) {
	if !wasiMountsSupported {
		t.Skip("mounts unsupported")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "fixture"), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	symlinkErr := os.Symlink(outside, filepath.Join(dir, "escape"))
	for _, tc := range []struct {
		name, path string
		rights     byte
		caps       WASICapabilities
		allow      bool
	}{
		{"read", "fixture", 2, WASICapabilities{Workspace: dir}, true},
		{"no mount", "fixture", 2, WASICapabilities{}, false},
		{"traversal", "../fixture", 2, WASICapabilities{Workspace: dir}, false},
		{"escaping symlink", "escape", 2, WASICapabilities{Workspace: dir}, false},
		{"write", "fixture", 64, WASICapabilities{Workspace: dir}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "escaping symlink" && symlinkErr != nil {
				t.Skipf("symlinks unavailable: %v", symlinkErr)
			}
			guest := filepath.Join(t.TempDir(), "probe.wasm")
			if err := os.WriteFile(guest, wasiOpenProbe(tc.path, tc.rights), 0600); err != nil {
				t.Fatal(err)
			}
			var out, stderr bytes.Buffer
			code, err := runWasmWithCapabilities(context.Background(), tc.caps, Plugin{Name: "probe", Path: guest, Type: TypeWasm}, ModeExec, nil, bytes.NewReader(nil), &out, &stderr)
			if err != nil || code != 0 || out.Len() < 4 {
				t.Fatalf("code=%d err=%v stdout=%x stderr=%q", code, err, out.Bytes(), stderr.String())
			}
			errno := binary.LittleEndian.Uint32(out.Bytes())
			if tc.name == "write" {
				// Wazero may return a read-only descriptor even when a
				// guest asks for FD_WRITE. Actual writes must fail.
				if errno == 0 && (out.Len() != 8 || binary.LittleEndian.Uint32(out.Bytes()[4:]) == 0) {
					t.Fatalf("write through read-only mount succeeded: %x", out.Bytes())
				}
				data, err := os.ReadFile(filepath.Join(dir, "fixture"))
				if err != nil || string(data) != "data" {
					t.Fatalf("mounted file changed: %q, %v", data, err)
				}
				return
			}
			if (errno == 0) != tc.allow {
				t.Fatalf("errno=%d allow=%v", errno, tc.allow)
			}
			if tc.allow && string(out.Bytes()[4:]) != "data" {
				t.Fatalf("guest read %q", out.Bytes()[4:])
			}
			if !tc.allow && out.Len() != 4 {
				t.Fatalf("unexpected guest output %x", out.Bytes())
			}
		})
	}
}

// wasiClockRandomProbe prints a realtime timestamp followed by random bytes.
func wasiClockRandomProbe() []byte {
	u := func(n int) []byte {
		var out []byte
		for {
			b := byte(n & 0x7f)
			n >>= 7
			if n != 0 {
				b |= 0x80
			}
			out = append(out, b)
			if n == 0 {
				return out
			}
		}
	}
	name := func(s string) []byte { return append(u(len(s)), []byte(s)...) }
	vec := func(items ...[]byte) []byte {
		out := u(len(items))
		for _, item := range items {
			out = append(out, item...)
		}
		return out
	}
	section := func(id byte, data []byte) []byte { return append(append([]byte{id}, u(len(data))...), data...) }
	imp := func(field string, typ byte) []byte {
		b := name("wasi_snapshot_preview1")
		b = append(b, name(field)...)
		return append(b, 0, typ)
	}
	types := vec([]byte{0x60, 3, 0x7f, 0x7e, 0x7f, 1, 0x7f}, []byte{0x60, 2, 0x7f, 0x7f, 1, 0x7f}, []byte{0x60, 4, 0x7f, 0x7f, 0x7f, 0x7f, 1, 0x7f}, []byte{0x60, 0, 0})
	imports := vec(imp("clock_time_get", 0), imp("random_get", 1), imp("fd_write", 2))
	exports := vec(append(append(name("memory"), 2), 0), append(append(name("_start"), 0), 3))
	// clock_time_get(realtime, 0, 0); random_get(8,16); fd_write(1,40,1,56)
	code := []byte{0, 0x41, 0, 0x42, 0, 0x41, 0, 0x10, 0, 0x1a, 0x41, 8, 0x41, 16, 0x10, 1, 0x1a, 0x41, 1, 0x41, 40, 0x41, 1, 0x41, 56, 0x10, 2, 0x1a, 0x0b}
	data := []byte{1, 0, 0x41, 40, 0x0b, 8, 0, 0, 0, 0, 24, 0, 0, 0}
	module := []byte{0, 0x61, 0x73, 0x6d, 1, 0, 0, 0}
	for _, s := range [][]byte{section(1, types), section(2, imports), section(3, vec([]byte{3})), section(5, vec([]byte{0, 1})), section(7, exports), section(10, vec(append(u(len(code)), code...))), section(11, data)} {
		module = append(module, s...)
	}
	return module
}

func TestWASIGuestClockAndRandomGrants(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sources.wasm")
	if err := os.WriteFile(path, wasiClockRandomProbe(), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(caps WASICapabilities) []byte {
		t.Helper()
		var out, stderr bytes.Buffer
		code, err := runWasmWithCapabilities(context.Background(), caps, Plugin{Name: "probe", Path: path, Type: TypeWasm}, ModeExec, nil, bytes.NewReader(nil), &out, &stderr)
		if err != nil || code != 0 || out.Len() != 24 {
			t.Fatalf("code=%d err=%v output=%x stderr=%q", code, err, out.Bytes(), stderr.String())
		}
		return out.Bytes()
	}
	first, second := run(WASICapabilities{}), run(WASICapabilities{})
	if !bytes.Equal(first[8:], second[8:]) {
		t.Fatal("default random source is not deterministic")
	}
	enabled := run(WASICapabilities{Clock: true, Random: true})
	timestamp := int64(binary.LittleEndian.Uint64(enabled[:8]))
	if delta := time.Duration(time.Now().UnixNano() - timestamp); delta < -time.Minute || delta > time.Minute {
		t.Fatalf("host clock outside tolerance: %d", timestamp)
	}
	if bytes.Equal(enabled[8:], first[8:]) {
		t.Fatal("granted random source produced deterministic default bytes")
	}
}

// wasiEnvironmentProbe prints the guest environment buffer including padding.
func wasiEnvironmentProbe() []byte {
	u := func(n int) []byte {
		var out []byte
		for {
			b := byte(n & 127)
			n >>= 7
			if n != 0 {
				b |= 128
			}
			out = append(out, b)
			if n == 0 {
				return out
			}
		}
	}
	name := func(s string) []byte { return append(u(len(s)), []byte(s)...) }
	vec := func(items ...[]byte) []byte {
		out := u(len(items))
		for _, item := range items {
			out = append(out, item...)
		}
		return out
	}
	section := func(id byte, data []byte) []byte { return append(append([]byte{id}, u(len(data))...), data...) }
	imp := func(field string, typ byte) []byte {
		b := name("wasi_snapshot_preview1")
		b = append(b, name(field)...)
		return append(b, 0, typ)
	}
	types := vec([]byte{0x60, 2, 0x7f, 0x7f, 1, 0x7f}, []byte{0x60, 4, 0x7f, 0x7f, 0x7f, 0x7f, 1, 0x7f}, []byte{0x60, 0, 0})
	imports := vec(imp("environ_get", 0), imp("fd_write", 1))
	exports := vec(append(append(name("memory"), 2), 0), append(append(name("_start"), 0), 2))
	// environ_get(2048,64); fd_write(1,32,1,48). iovec points at 64, len 1024.
	code := []byte{0, 0x41, 0x80, 0x10, 0x41, 0xc0, 0, 0x10, 0, 0x1a, 0x41, 1, 0x41, 32, 0x41, 1, 0x41, 48, 0x10, 1, 0x1a, 0x0b}
	data := []byte{1, 0, 0x41, 32, 0x0b, 8, 64, 0, 0, 0, 0, 4, 0, 0}
	module := []byte{0, 0x61, 0x73, 0x6d, 1, 0, 0, 0}
	for _, s := range [][]byte{section(1, types), section(2, imports), section(3, vec([]byte{2})), section(5, vec([]byte{0, 1})), section(7, exports), section(10, vec(append(u(len(code)), code...))), section(11, data)} {
		module = append(module, s...)
	}
	return module
}

func TestWASIGuestEnvironmentUsesGuestPaths(t *testing.T) {
	if !wasiMountsSupported {
		t.Skip("mounts unsupported")
	}
	dir := t.TempDir()
	path := filepath.Join(t.TempDir(), "env.wasm")
	if err := os.WriteFile(path, wasiEnvironmentProbe(), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		caps WASICapabilities
		want bool
	}{{"none", WASICapabilities{}, false}, {"workspace", WASICapabilities{Workspace: dir}, true}} {
		t.Run(tc.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			code, err := runWasmWithCapabilities(context.Background(), tc.caps, Plugin{Name: "probe", Path: path, Type: TypeWasm}, ModeExec, nil, bytes.NewReader(nil), &out, &stderr)
			if err != nil || code != 0 {
				t.Fatalf("code=%d err=%v stderr=%q", code, err, stderr.String())
			}
			if got := bytes.Contains(out.Bytes(), []byte("SKY_WORKSPACE_ROOT=/workspace\x00")); got != tc.want {
				t.Fatalf("guest workspace variable present=%v", got)
			}
			if bytes.Contains(out.Bytes(), []byte(dir)) {
				t.Fatal("guest received host directory")
			}
		})
	}
}
