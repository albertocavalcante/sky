package skytest

import (
	"fmt"
	"strings"
)

// repoFlag collects -repo NAME=DIR. DIR is relative to the current directory.
type repoFlag map[string]string

func (r repoFlag) String() string { return "" }

func (r repoFlag) Set(value string) error {
	name, dir, ok := strings.Cut(value, "=")
	if !ok {
		return fmt.Errorf("want NAME=DIR")
	}
	if _, ok := r[name]; ok {
		return fmt.Errorf("repository %q is mapped twice", name)
	}
	r[name] = dir
	return nil
}
