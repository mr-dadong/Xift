//go:build windows

package windows

import (
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// batchDirBufSize is one directory-enumeration buffer. 128 KiB holds roughly
// 800 average records, cutting kernel round trips on large directories without
// pinning large buffers per worker.
const batchDirBufSize = 128 * 1024

// fileIDBothDirInfo mirrors FILE_ID_BOTH_DIR_INFO. Declaring FileName as a
// one-element array lets unsafe.Offsetof derive the name offset, so the struct
// stays correct without hardcoding a platform-specific header size.
type fileIDBothDirInfo struct {
	NextEntryOffset uint32
	FileIndex       uint32
	CreationTime    windows.Filetime
	LastAccessTime  windows.Filetime
	LastWriteTime   windows.Filetime
	ChangeTime      windows.Filetime
	EndOfFile       int64
	AllocationSize  int64
	FileAttributes  uint32
	FileNameLength  uint32
	EaSize          uint32
	ShortNameLength int8
	ShortName       [12]uint16
	FileID          int64
	FileName        [1]uint16
}

// batchDirNameOffset is the byte offset of FileName inside one record.
var batchDirNameOffset = uint32(unsafe.Offsetof(fileIDBothDirInfo{}.FileName))

// batchDirEntry is one directory entry decoded from FILE_ID_BOTH_DIR_INFO.
// All fields are read-only metadata supplied by the kernel in the same call,
// so no per-entry handle is opened.
type batchDirEntry struct {
	name  string
	frn   uint64
	size  int64
	mtime int64
	attrs uint32
}

// openBatchDir opens a directory handle for batched enumeration. The handle is
// strictly read-only and never requests write access.
func openBatchDir(dirPath string) (windows.Handle, error) {
	p16, err := windows.UTF16PtrFromString(dirPath)
	if err != nil {
		return windows.InvalidHandle, err
	}
	return windows.CreateFile(
		p16,
		windows.FILE_LIST_DIRECTORY|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_SEQUENTIAL_SCAN,
		0,
	)
}

// dirMtimeFromHandle returns the authoritative last-write time of an open
// directory. Directory timestamps returned by a parent's batch listing can lag
// the MFT record by a directory-update window, which would make two scans of an
// unchanged tree disagree; the handle value does not.
func dirMtimeFromHandle(h windows.Handle) (int64, bool) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return 0, false
	}
	return info.LastWriteTime.Nanoseconds(), true
}

// readDirBatchHandle enumerates an already-open directory handle, returning
// every entry with its name, file reference number, size, mtime and attributes
// from one buffered kernel call sequence.
func readDirBatchHandle(h windows.Handle, buf []byte) ([]batchDirEntry, error) {
	return readDirBatchHandleInto(h, buf, nil)
}

// readDirBatchHandleInto appends decoded directory entries into dst[:0],
// allowing scan workers to reuse backing arrays across directories.
func readDirBatchHandleInto(h windows.Handle, buf []byte, dst []batchDirEntry) ([]batchDirEntry, error) {
	buf = usableBatchBuf(buf)
	out := dst[:0]
	if cap(out) == 0 {
		out = make([]batchDirEntry, 0, 64)
	}
	class := uint32(windows.FileIdBothDirectoryRestartInfo)
	for {
		err := windows.GetFileInformationByHandleEx(h, class, &buf[0], uint32(len(buf)))
		if err != nil {
			if err == windows.ERROR_NO_MORE_FILES {
				return out, nil
			}
			return out, err
		}
		class = windows.FileIdBothDirectoryInfo
		off := uint32(0)
		for {
			if off+batchDirNameOffset > uint32(len(buf)) {
				// The kernel only ever returns whole records; a short tail means
				// the buffer ended. Stop this batch instead of failing the scan.
				break
			}
			rec := (*fileIDBothDirInfo)(unsafe.Pointer(&buf[off]))
			nameEnd := off + batchDirNameOffset + rec.FileNameLength
			if nameEnd > uint32(len(buf)) {
				break
			}
			name := decodeUTF16Name(unsafe.Slice(
				(*uint16)(unsafe.Pointer(&buf[off+batchDirNameOffset])),
				int(rec.FileNameLength)/2,
			))
			if name != "." && name != ".." && name != "" {
				out = append(out, batchDirEntry{
					name:  name,
					frn:   uint64(rec.FileID),
					size:  rec.EndOfFile,
					mtime: rec.LastWriteTime.Nanoseconds(),
					attrs: rec.FileAttributes,
				})
			}
			if rec.NextEntryOffset == 0 {
				break
			}
			off += rec.NextEntryOffset
			if off == 0 || off >= uint32(len(buf)) {
				break
			}
		}
	}
}

// readDirBatch opens dirPath, enumerates it and closes the handle.
func readDirBatch(dirPath string, buf []byte) ([]batchDirEntry, error) {
	h, err := openBatchDir(dirPath)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(h)
	return readDirBatchHandle(h, buf)
}

// newBatchDirBuf allocates a directory-enumeration buffer whose first byte is
// 8-byte aligned. The kernel fills this buffer with 64-bit fields and rejects a
// pointer that is only 4-byte aligned with ERROR_NOACCESS (998), which a plain
// []byte can legitimately be depending on its stack/heap slot.
func newBatchDirBuf(size int) []byte {
	if size < batchDirBufSize {
		size = batchDirBufSize
	}
	size = (size + 7) &^ 7
	words := make([]uint64, size/8)
	return unsafe.Slice((*byte)(unsafe.Pointer(&words[0])), size)
}

// usableBatchBuf returns buf when it is big enough and 8-byte aligned,
// otherwise a freshly allocated aligned buffer.
func usableBatchBuf(buf []byte) []byte {
	if len(buf) >= batchDirBufSize && uintptr(unsafe.Pointer(&buf[0]))%8 == 0 {
		return buf
	}
	return newBatchDirBuf(batchDirBufSize)
}

// batchEnumAvailable reports whether batched enumeration works for dirPath.
// It is used to pick ScanModeBatch over ScanModeBasic on older kernels or
// filesystems that do not implement FileIdBothDirectoryInfo.
func batchEnumAvailable(dirPath string) bool {
	_, err := readDirBatch(dirPath, nil)
	return err == nil
}

// decodeUTF16Name decodes a fixed-length UTF-16 filename from kernel directory
// buffers. Most filenames are pure ASCII, so a stack-buffered ASCII fast path
// avoids the intermediate []rune allocation of windows.UTF16ToString.
func decodeUTF16Name(u []uint16) string {
	n := len(u)
	if n == 0 {
		return ""
	}
	var stack [256]byte
	var dst []byte
	if n <= len(stack) {
		dst = stack[:n]
	}
	for i, c := range u {
		if c == 0 {
			if dst != nil {
				return string(dst[:i])
			}
			return string(utf16.Decode(u[:i]))
		}
		if c >= 0x80 {
			// Fall back to full UTF-16 decoding (stopping at any embedded NUL).
			end := len(u)
			for j := i + 1; j < len(u); j++ {
				if u[j] == 0 {
					end = j
					break
				}
			}
			return string(utf16.Decode(u[:end]))
		}
		if dst == nil {
			dst = make([]byte, n)
			for k := 0; k < i; k++ {
				dst[k] = byte(u[k])
			}
		}
		dst[i] = byte(c)
	}
	return string(dst)
}
