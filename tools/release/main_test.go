package main

import (
	"strings"
	"testing"
)

func TestParseBuildInfo(t *testing.T) {
	const fullHash = "0123456789abcdef0123456789abcdef01234567"

	tests := []struct {
		name string
		raw  string
		want buildInfo
	}{
		{
			name: "utc timestamp",
			raw:  fullHash + "\n2026-04-12T15:04:05Z\n",
			want: buildInfo{
				Version: "v0.0.0-20260412150405-0123456789ab",
				Commit:  fullHash,
				Date:    "2026-04-12T15:04:05Z",
			},
		},
		{
			name: "non-utc offset normalized to utc in version",
			raw:  fullHash + "\n2026-04-12T10:30:00-07:00\n",
			want: buildInfo{
				Version: "v0.0.0-20260412173000-0123456789ab",
				Commit:  fullHash,
				Date:    "2026-04-12T10:30:00-07:00",
			},
		},
		{
			name: "crlf and surrounding whitespace",
			raw:  "  " + fullHash + "\r\n2026-04-12T15:04:05+02:00\r\n",
			want: buildInfo{
				Version: "v0.0.0-20260412130405-0123456789ab",
				Commit:  fullHash,
				Date:    "2026-04-12T15:04:05+02:00",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseBuildInfo(tc.raw)
			if err != nil {
				t.Fatalf("parseBuildInfo(%q) unexpected error: %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("parseBuildInfo(%q) = %+v, want %+v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestParseBuildInfoErrors(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantSub string
	}{
		{
			name:    "empty output",
			raw:     "",
			wantSub: "unexpected git show output",
		},
		{
			name:    "missing date line",
			raw:     "0123456789abcdef0123456789abcdef01234567\n",
			wantSub: "unexpected git show output",
		},
		{
			name:    "empty commit line",
			raw:     "\n2026-04-12T15:04:05Z\n",
			wantSub: "unexpected git show output",
		},
		{
			name:    "short commit hash",
			raw:     "0123456789a\n2026-04-12T15:04:05Z\n",
			wantSub: "shorter than 12 characters",
		},
		{
			name:    "invalid date",
			raw:     "0123456789abcdef0123456789abcdef01234567\nnot-a-date\n",
			wantSub: "parsing commit date",
		},
		{
			name:    "extra trailing line",
			raw:     "0123456789abcdef0123456789abcdef01234567\n2026-04-12T15:04:05Z\nextra\n",
			wantSub: "parsing commit date",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseBuildInfo(tc.raw)
			if err == nil {
				t.Fatalf("parseBuildInfo(%q) succeeded, want error containing %q", tc.raw, tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("parseBuildInfo(%q) error = %q, want substring %q", tc.raw, err.Error(), tc.wantSub)
			}
		})
	}
}
