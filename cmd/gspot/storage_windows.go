package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Only run after acquiring the dashboard port. Move the entire profile
// once, including pending trims, without reading or rewriting credentials.
func prepareProfile(local string) (string, error) {
	if local == "" {
		return "", errors.New("LOCALAPPDATA is missing")
	}
	dir := filepath.Join(local, "GSpotClipAlbion")
	if _, err := os.Stat(filepath.Join(dir, "state.dpapi")); err == nil {
		return dir, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	for _, name := range []string{"GFrapsClipAlbion", "GForceClipAlbion"} {
		old := filepath.Join(local, name)
		if _, err := os.Stat(filepath.Join(old, "state.dpapi")); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return "", err
		}
		if err := os.Rename(old, dir); err != nil {
			return "", fmt.Errorf("could not move the previous profile to %s: %w", dir, err)
		}
		return dir, nil
	}
	return dir, os.MkdirAll(dir, 0700)
}

func protect(data []byte, encrypt bool) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("empty settings file")
	}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	var err error
	if encrypt {
		err = windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, fmt.Errorf("Windows data protection: %w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return bytes.Clone(unsafe.Slice(out.Data, out.Size)), nil
}

func (s *state) load(path string) error {
	// Older profiles have no language or automatic sharing settings.
	s.Language = "en"
	s.AutoPost.Kills = true
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	data, err = protect(data, false)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, s); err != nil {
		return err
	}
	// Older builds saved a placeholder name when only the language was set.
	if s.Settings.Folder == "" {
		s.Settings.Player = ""
	}
	return nil
}

func (s *state) save(path string) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	data, err = protect(data, true)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", data, 0600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func openClip(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	// Deny writers while measuring or uploading a recording.
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), path), nil
}
