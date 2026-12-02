//go:build windows

package provider

import (
	"fmt"
	"syscall"
	"unsafe"
)

const ioctlStorageGetDeviceNumber = 0x2D1080

type storageDeviceNumber struct {
	DeviceType      uint32
	DeviceNumber    uint32
	PartitionNumber uint32
}

// DeviceKey returns "dev:<n>" for the physical disk that backs vol.
// IOCTL_STORAGE_GET_DEVICE_NUMBER reports the disk number, so two partitions of
// one disk (C: and D:) share a key and serialize. An unopenable volume or a
// failed IOCTL yields "", which serializes every volume.
func DeviceKey(vol VolumeInfo) string {
	root := vol.RootPath
	if len(root) < 2 || root[1] != ':' {
		return ""
	}
	name, err := syscall.UTF16PtrFromString(`\\.\` + root[:2])
	if err != nil {
		return ""
	}
	h, err := syscall.CreateFile(name, 0,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(h)

	var out storageDeviceNumber
	var returned uint32
	err = syscall.DeviceIoControl(h, ioctlStorageGetDeviceNumber, nil, 0,
		(*byte)(unsafe.Pointer(&out)), uint32(unsafe.Sizeof(out)), &returned, nil)
	if err != nil || returned < uint32(unsafe.Sizeof(out)) {
		return ""
	}
	return fmt.Sprintf("dev:%d", out.DeviceNumber)
}
