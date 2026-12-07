//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// expectedLogPath is the --log argument as a full path with every 8.3 short
// name expanded, the form GetFinalPathNameByHandle reports. GetLongPathName
// expands names; it does not follow a junction, so a path through one stays
// different from where its handle resolves.
func expectedLogPath(p string) (string, error) {
	if !filepath.IsAbs(p) {
		return "", errors.New("not an absolute path")
	}
	p = filepath.Clean(p)
	u, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", err
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetLongPathName(u, &buf[0], uint32(len(buf)))
	if err != nil {
		return "", err
	}
	if int(n) > len(buf) {
		return "", errors.New("the path is too long")
	}
	return windows.UTF16ToString(buf[:n]), nil
}

// openLogFile opens p for read and append (FILE_APPEND_DATA without
// FILE_WRITE_DATA: every write goes to the end), not following a reparse
// point in its last component and with no delete sharing, so the file cannot
// be renamed away while it is held, and reads the facts from that handle.
func openLogFile(p string) (*os.File, logFacts, error) {
	u, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return nil, logFacts{}, err
	}
	h, err := windows.CreateFile(u, windows.GENERIC_READ|windows.FILE_APPEND_DATA,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, logFacts{}, err
	}
	fa, err := logHandleFacts(h)
	if err != nil {
		_ = windows.CloseHandle(h)
		return nil, logFacts{}, err
	}
	return os.NewFile(uintptr(h), p), fa, nil
}

// GetFinalPathNameByHandle's flags: the normalized name, with a drive letter.
const (
	fileNameNormalized = 0x0 // FILE_NAME_NORMALIZED
	volumeNameDOS      = 0x0 // VOLUME_NAME_DOS
)

func logHandleFacts(h windows.Handle) (logFacts, error) {
	var fa logFacts
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return fa, err
	}
	fa.Reparse = info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	ft, err := windows.GetFileType(h)
	if err != nil {
		return fa, err
	}
	fa.Regular = ft == windows.FILE_TYPE_DISK && info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0
	fa.Links = uint64(info.NumberOfLinks)
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fa, err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return fa, err
	}
	if owner == nil {
		return fa, errors.New("it has no owner")
	}
	fa.Owner = owner.String()
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), fileNameNormalized|volumeNameDOS)
	if err != nil {
		return fa, err
	}
	if int(n) > len(buf) {
		return fa, errors.New("its path is too long")
	}
	fa.Path = windows.UTF16ToString(buf[:n])
	if fa.Regular && !fa.Reparse {
		head := make([]byte, logHead)
		var got uint32
		if err := windows.ReadFile(h, head, &got, nil); err != nil && err != windows.ERROR_HANDLE_EOF {
			return fa, err
		}
		fa.FirstLine = firstLine(head[:got])
	}
	return fa, nil
}
