package wizard

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// exchange swaps two directories in one step.
func exchange(a, b string) error {
	return unix.Renameat2(unix.AT_FDCWD, a, unix.AT_FDCWD, b, unix.RENAME_EXCHANGE)
}

// MountPoint tells whether something is mounted at dir or below it. The first
// can't be renamed. The second goes along, but after a reboot it is mounted at the
// old place again and hides what is there.
func MountPoint(dir string) bool {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	mounts, err := os.ReadFile("/proc/self/mountinfo")
	return err == nil && mountedAt(string(mounts), dir)
}

// mountedAt reads the format of /proc/self/mountinfo, see proc_pid_mountinfo(5).
func mountedAt(mounts, dir string) bool {
	escaped := strings.NewReplacer(`\`, `\134`, " ", `\040`, "\t", `\011`, "\n", `\012`).Replace(dir)
	for line := range strings.Lines(mounts) {
		if fields := strings.Fields(line); len(fields) > 4 && (fields[4] == escaped || strings.HasPrefix(fields[4], strings.TrimSuffix(escaped, "/")+"/")) {
			return true
		}
	}
	return false
}
