//go:build !linux

package wizard

import "errors"

func exchange(a, b string) error { return errors.ErrUnsupported }

// MountPoint is only known on Linux.
func MountPoint(dir string) bool { return false }
