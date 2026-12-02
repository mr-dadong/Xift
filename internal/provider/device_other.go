//go:build !windows && !linux && !darwin

package provider

// DeviceKey reports no device identity on platforms without introspection, so
// volume enumeration stays strictly serial there.
func DeviceKey(VolumeInfo) string {
	return ""
}
