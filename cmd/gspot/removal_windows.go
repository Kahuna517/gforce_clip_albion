package main

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
)

var (
	errRemoveChanged   = errors.New("this replay changed or is being shared. Close this window and check the queue")
	errOriginalChanged = errors.New("the original MP4 is missing or changed. No file was deleted. You can still remove the card")
	errOriginalBusy    = errors.New("the original MP4 is in use. Close any player using it and try again")
	errDeleteDenied    = errors.New("Windows could not delete the original MP4. Check the file permissions and try again")
)

type fileIdentity struct {
	Volume  uint32
	Index   uint64
	Created int64
}

func identityOf(info windows.ByHandleFileInformation) fileIdentity {
	return fileIdentity{
		Volume:  info.VolumeSerialNumber,
		Index:   uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow),
		Created: info.CreationTime.Nanoseconds(),
	}
}

func identifyFile(file *os.File) (fileIdentity, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &info); err != nil {
		return fileIdentity{}, err
	}
	return identityOf(info), nil
}

// Older cards have a filename, size and timestamp. Only bind an existing
// file when all three still match. Missing originals remain removable as cards.
func (s *state) identifyExistingClips() bool {
	changed := false
	for _, c := range s.Clips {
		if c.Original != (fileIdentity{}) || s.Settings.Folder == "" {
			continue
		}
		file, err := c.open(s.Settings.Folder)
		if err != nil {
			continue
		}
		id, err := identifyFile(file)
		file.Close()
		if err == nil {
			c.Original = id
			changed = true
		}
	}
	return changed
}

func (c *clip) deleteOriginal(folder string) error {
	if !filepath.IsAbs(folder) || !c.validName() || c.Original == (fileIdentity{}) {
		return errOriginalChanged
	}
	path, err := windows.UTF16PtrFromString(filepath.Join(folder, c.Name))
	if err != nil {
		return errOriginalChanged
	}
	// Inspect and delete through one exclusive handle. Never follow a
	// replacement link or re-open a filename after checking the original.
	h, err := windows.CreateFile(path, windows.GENERIC_READ|windows.DELETE, 0, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		switch {
		case errors.Is(err, windows.ERROR_SHARING_VIOLATION):
			return errOriginalBusy
		case errors.Is(err, os.ErrNotExist):
			return errOriginalChanged
		default:
			return errDeleteDenied
		}
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return errOriginalChanged
	}
	size := int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow)
	modified := time.Unix(0, info.LastWriteTime.Nanoseconds())
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 ||
		identityOf(info) != c.Original || size != c.Size || !modified.Equal(c.End) {
		return errOriginalChanged
	}
	// FILE_DISPOSITION_INFO contains one BOOLEAN. Windows removes the
	// verified file when this handle closes, bypassing the Recycle Bin.
	deleteFile := byte(1)
	if err := windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &deleteFile, 1); err != nil {
		return errDeleteDenied
	}
	return nil
}
