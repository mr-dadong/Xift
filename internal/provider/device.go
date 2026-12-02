package provider

// DeviceKeyFunc reports an opaque key that identifies the physical device
// backing vol. Volumes sharing a key must not be enumerated concurrently; an
// empty key means the device is unknown.
type DeviceKeyFunc func(vol VolumeInfo) string

// GroupVolumesByDevice splits volume indexes into enumeration tracks: indexes
// sharing one device key form a serial track, and different tracks may run in
// parallel. Any unknown key collapses every volume into a single serial track,
// because a wrong parallel decision would add IO contention instead of hiding
// it.
func GroupVolumesByDevice(vols []VolumeInfo) [][]int {
	return GroupVolumesByDeviceWith(vols, DeviceKey)
}

// GroupVolumesByDeviceWith is GroupVolumesByDevice with an explicit key
// resolver, for tests and platforms without device introspection.
func GroupVolumesByDeviceWith(vols []VolumeInfo, key DeviceKeyFunc) [][]int {
	if key == nil {
		key = DeviceKey
	}
	keys := make([]string, len(vols))
	unknown := false
	for i, vol := range vols {
		keys[i] = key(vol)
		if keys[i] == "" {
			unknown = true
		}
	}
	if unknown || len(vols) <= 1 {
		all := make([]int, len(vols))
		for i := range vols {
			all[i] = i
		}
		return [][]int{all}
	}
	order := make([]string, 0, len(vols))
	byKey := make(map[string][]int, len(vols))
	for i, k := range keys {
		if _, seen := byKey[k]; !seen {
			order = append(order, k)
		}
		byKey[k] = append(byKey[k], i)
	}
	groups := make([][]int, 0, len(order))
	for _, k := range order {
		groups = append(groups, byKey[k])
	}
	return groups
}
