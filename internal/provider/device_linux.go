//go:build linux

package provider

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

// DeviceKey resolves the physical block device that backs vol through
// /proc/self/mountinfo and sysfs. Partitions map to their parent disk so two
// partitions of one disk serialize. Anything unresolvable yields "", which
// serializes every volume.
func DeviceKey(vol VolumeInfo) string {
	root := filepath.Clean(vol.RootPath)
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return ""
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 5 || filepath.Clean(fields[4]) != root {
			continue
		}
		target, err := os.Readlink(filepath.Join("/sys/dev/block", fields[2]))
		if err != nil {
			return ""
		}
		base := filepath.Base(target)
		parent := filepath.Base(filepath.Dir(target))
		if parent != "block" && strings.HasPrefix(base, parent) {
			return "dev:" + parent
		}
		return "dev:" + base
	}
	return ""
}
