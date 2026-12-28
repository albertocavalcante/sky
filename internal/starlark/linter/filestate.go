package linter

import (
	"errors"
	"io/fs"
	"time"
)

// FileState identifies the content of a file: as long as the state stays the same,
// so does the content. Only a program that keeps writing through a memory mapping
// can break this on some systems. The zero value identifies nothing.
type FileState struct {
	kind         fileStateKind
	dev, ino     uint64
	size, change int64 // change is the time of the last change, which programs cannot set
}

type fileStateKind uint8

const (
	stateUnknown fileStateKind = iota
	stateAbsent
	stateRegular
)

// Known reports whether the state identifies something.
func (s FileState) Known() bool { return s.kind != stateUnknown }

// Absent reports whether there was no file.
func (s FileState) Absent() bool { return s.kind == stateAbsent }

// settleTime is how old a change must be to identify the content. A second change
// that comes sooner can get the same time, because clocks of file systems tick.
const settleTime = 2 * time.Second

func fileStateOf(info fs.FileInfo, err error, now time.Time) FileState {
	if errors.Is(err, fs.ErrNotExist) {
		return FileState{kind: stateAbsent}
	}
	if err != nil || !info.Mode().IsRegular() {
		return FileState{}
	}
	dev, ino, change, ok := changeOf(info)
	if !ok || now.Sub(time.Unix(0, change)) < settleTime {
		return FileState{}
	}
	return FileState{kind: stateRegular, dev: dev, ino: ino, size: info.Size(), change: change}
}
