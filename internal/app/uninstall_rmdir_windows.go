package app

import (
	"errors"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func openCacheEntry(dir *os.File, name string) (*os.File, error) {
	handle, err := openCacheAt(dir.Fd(), name, windows.FILE_GENERIC_READ, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		return nil, cacheDirectoryWindowsError(err)
	}
	return os.NewFile(uintptr(handle), name), nil
}

func openCacheAt(parent uintptr, name string, access, options uint32) (windows.Handle, error) {
	objectName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return windows.InvalidHandle, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{
		RootDirectory: windows.Handle(parent),
		ObjectName:    objectName,
	}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&handle, access, &attrs, &status, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN,
		options|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	return handle, err
}

func unlinkCacheDirectory(parent uintptr, name string) error {
	dir, err := openCacheAt(parent, name, windows.DELETE|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, windows.FILE_DIRECTORY_FILE)
	if err != nil {
		return cacheDirectoryWindowsError(err)
	}
	defer func() { _ = windows.CloseHandle(dir) }()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(dir, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return syscall.ENOTDIR
	}
	return disposeCacheDirectory(dir, info.FileAttributes)
}

func disposeCacheDirectory(dir windows.Handle, attrs uint32) error {
	var status windows.IO_STATUS_BLOCK
	flags := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS | windows.FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE)
	err := windows.NtSetInformationFile(dir, &status, (*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags)), windows.FileDispositionInformationEx) //nolint:gosec // native FILE_DISPOSITION_INFORMATION_EX is a uint32
	if !errors.Is(err, windows.STATUS_INVALID_INFO_CLASS) && !errors.Is(err, windows.STATUS_INVALID_PARAMETER) && !errors.Is(err, windows.STATUS_NOT_SUPPORTED) {
		return cacheDirectoryWindowsError(err)
	}

	deleteFile := byte(1)
	if attrs&windows.FILE_ATTRIBUTE_READONLY == 0 {
		return windows.SetFileInformationByHandle(dir, windows.FileDispositionInfo, &deleteFile, 1)
	}
	writable, _, err := reopenCacheDirectory.Call(uintptr(dir), windows.FILE_WRITE_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS)
	if windows.Handle(writable) == windows.InvalidHandle {
		return err
	}
	defer func() { _ = windows.CloseHandle(windows.Handle(writable)) }()
	if err := setCacheDirectoryAttributes(windows.Handle(writable), attrs&^windows.FILE_ATTRIBUTE_READONLY); err != nil {
		return err
	}
	if err := windows.SetFileInformationByHandle(dir, windows.FileDispositionInfo, &deleteFile, 1); err != nil {
		if restoreErr := setCacheDirectoryAttributes(windows.Handle(writable), attrs); restoreErr != nil {
			return restoreErr
		}
		return err
	}
	return nil
}

var reopenCacheDirectory = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReOpenFile")

func setCacheDirectoryAttributes(dir windows.Handle, attrs uint32) error {
	info := struct {
		_          [4]int64
		attributes uint32
		_          uint32
	}{attributes: attrs}
	return windows.SetFileInformationByHandle(dir, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))) //nolint:gosec // buffer matches the native FILE_BASIC_INFO layout
}

func cacheDirectoryWindowsError(err error) error {
	var status windows.NTStatus
	if errors.As(err, &status) {
		if status == windows.STATUS_NOT_A_DIRECTORY {
			return syscall.ENOTDIR
		}
		return status.Errno()
	}
	return err
}
