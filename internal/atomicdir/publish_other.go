//go:build !linux && !darwin && !windows

package atomicdir

import "errors"

// Publish fails closed on platforms without an exclusive directory rename.
func Publish(stage, name string) error {
	return errors.ErrUnsupported
}
