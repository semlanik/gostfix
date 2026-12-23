package wizard

import "testing"

func TestMountPoint(t *testing.T) {
	const mounts = `22 1 8:1 / / rw,relatime shared:1 - ext4 /dev/sda1 rw
40 22 8:17 / /srv/mail\040data rw,relatime shared:20 - ext4 /dev/sdb1 rw
41 22 8:1 /home/x /srv/bind rw - ext4 /dev/sda1 rw
`
	for dir, want := range map[string]bool{"/": true, "/srv/mail data": true, "/srv/bind": true, "/srv": true, "/srv/mail": false, "/srv/bin": false, "/home/x": false} {
		if got := mountedAt(mounts, dir); got != want {
			t.Errorf("mountedAt(%q) = %v", dir, got)
		}
	}
	if !MountPoint("/proc") || MountPoint(t.TempDir()) {
		t.Error("the mounts of this system aren't read")
	}
}
