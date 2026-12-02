package provider

import (
	"reflect"
	"testing"
)

// TestGroupVolumesByDevice verifies volumes on the same physical device share
// one serial track, different devices get parallel tracks, and any unknown
// device collapses everything back to a single serial track.
func TestGroupVolumesByDevice(t *testing.T) {
	vols := []VolumeInfo{
		{VolID: 1, RootPath: `C:\`},
		{VolID: 2, RootPath: `D:\`},
		{VolID: 3, RootPath: `E:\`},
	}
	keys := map[uint16]string{1: "disk:1", 2: "disk:1", 3: "disk:0"}

	t.Run("two devices", func(t *testing.T) {
		groups := GroupVolumesByDeviceWith(vols, func(v VolumeInfo) string { return keys[v.VolID] })
		want := [][]int{{0, 1}, {2}}
		if !reflect.DeepEqual(groups, want) {
			t.Fatalf("groups = %v, want %v", groups, want)
		}
	})

	t.Run("all unknown degrades to serial", func(t *testing.T) {
		groups := GroupVolumesByDeviceWith(vols, func(VolumeInfo) string { return "" })
		want := [][]int{{0, 1, 2}}
		if !reflect.DeepEqual(groups, want) {
			t.Fatalf("groups = %v, want one serial group %v", groups, want)
		}
	})

	t.Run("any unknown degrades everything to serial", func(t *testing.T) {
		groups := GroupVolumesByDeviceWith(vols, func(v VolumeInfo) string {
			if v.VolID == 2 {
				return ""
			}
			return keys[v.VolID]
		})
		want := [][]int{{0, 1, 2}}
		if !reflect.DeepEqual(groups, want) {
			t.Fatalf("groups = %v, want one serial group %v", groups, want)
		}
	})

	t.Run("single volume", func(t *testing.T) {
		groups := GroupVolumesByDeviceWith(vols[:1], func(VolumeInfo) string { return "disk:1" })
		want := [][]int{{0}}
		if !reflect.DeepEqual(groups, want) {
			t.Fatalf("groups = %v, want %v", groups, want)
		}
	})
}
