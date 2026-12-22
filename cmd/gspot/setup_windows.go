package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func checkRecordingFolder(folder, player string) error {
	if player == "" || strings.ContainsAny(player, "\r\n") {
		return errors.New("enter your Albion character name")
	}
	if !filepath.IsAbs(folder) {
		return errors.New("enter the full path to your Albion replay folder")
	}
	if _, err := os.ReadDir(folder); err != nil {
		return errors.New("cannot read the replay folder. Check the path and folder permissions")
	}
	return nil
}

// These checks never start a capture, save a video, or change PC settings.
// Installation alone cannot confirm network access. The Test mode does that.
type setupChecks struct {
	Reader, Runtime, Npcap, FFmpeg bool
	Replay                         string
}

func checkSetup(ctx context.Context) setupChecks {
	var checks setupChecks
	reader, err := readerPath()
	checks.Reader = err == nil && installedFile(reader)
	checks.Runtime = hasRuntime10()
	system, err := windows.GetSystemDirectory()
	checks.Npcap = err == nil && installedFile(filepath.Join(system, "drivers", "npcap.sys")) && installedFile(filepath.Join(system, "wpcap.dll"))
	_, err = exec.LookPath("ffmpeg.exe")
	checks.FFmpeg = err == nil
	err = checkReplay(ctx)
	switch {
	case err == nil:
		checks.Replay = "on"
	case errors.Is(err, errReplayOff):
		checks.Replay = "off"
	default:
		checks.Replay = "unavailable"
	}
	return checks
}

func installedFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func hasRuntime10() bool {
	// The .NET installer records x64 runtimes in the 32-bit registry view.
	key, err := registry.OpenKey(registry.LOCAL_MACHINE,
		`SOFTWARE\dotnet\Setup\InstalledVersions\x64\sharedfx\Microsoft.NETCore.App`, registry.QUERY_VALUE|registry.WOW64_32KEY)
	if err != nil {
		return false
	}
	defer key.Close()
	versions, err := key.ReadValueNames(0)
	if err != nil {
		return false
	}
	for _, v := range versions {
		if strings.HasPrefix(v, "10.0.") && !strings.Contains(v, "-") {
			if installed, _, err := key.GetIntegerValue(v); err == nil && installed == 1 {
				return true
			}
		}
	}
	return false
}
