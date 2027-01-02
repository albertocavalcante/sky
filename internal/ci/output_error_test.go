package ci

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

type fullDisk struct{}

func (fullDisk) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

func TestUnwritableOutputFails(t *testing.T) {
	var stderr bytes.Buffer
	in := strings.NewReader(`{"passed":1,"failed":0,"results":[{"file":"a_test.star","tests":[{"name":"test_a","passed":true}]}]}`)
	code := Run([]string{"--system=generic"}, in, fullDisk{}, &stderr)
	if code != exitError || !strings.Contains(stderr.String(), "sky-ci: writing output: no space left on device") {
		t.Errorf("exit %d, stderr %q", code, stderr.String())
	}
}
