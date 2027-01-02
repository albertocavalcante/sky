package skyrepl

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

type fullDisk struct{}

func (fullDisk) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

func TestUnwritableOutputFails(t *testing.T) {
	var stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-e", "print(1)"}, strings.NewReader(""), fullDisk{}, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "skyrepl: writing output: no space left on device") {
		t.Errorf("exit %d, stderr %q", code, stderr.String())
	}
}
