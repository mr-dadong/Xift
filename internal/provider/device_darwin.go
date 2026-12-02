//go:build darwin

package provider

import (
	"fmt"
	"syscall"
)

// DeviceKey keys volumes by the mounted filesystem id; two volumes sharing one
// physical disk normally share the fsid of the underlying container. A stat
// failure yields "", which serializes every volume.
func DeviceKey(vol VolumeInfo) string {
	var st syscall.Statfs_t
	if err := syscall.Statfs(vol.RootPath, &st); err != nil {
		return ""
	}
	return fmt.Sprintf("fsid:%d:%d", st.Fsid.Val[0], st.Fsid.Val[1])
}
