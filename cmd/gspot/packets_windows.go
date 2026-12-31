package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

// One-way, local notifications from the separate Statistics Analysis Tool
// reader. No packets, server addresses or combat logs enter the queue.
type packetEvent struct {
	Type              string
	Listening, Linked bool
	At                int64
	Victim, Message   string
	PvPFame           *uint32 // nil means the reader could not confirm a personal reward.
}

func readerPath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(exe), "capture", "GSpot.Capture.exe"), nil
}

func startPacketReader(ctx context.Context, player string) (<-chan packetEvent, error) {
	path, err := readerPath()
	if err != nil {
		return nil, err
	}
	return runPacketReader(ctx, path, player)
}

func runPacketReader(ctx context.Context, path, player string) (<-chan packetEvent, error) {
	cmd := exec.CommandContext(ctx, path)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, fmt.Errorf("cannot start the Albion packet reader. Keep the capture folder next to GSpot.exe: %w", err)
	}
	// Leave stdin open during capture. If GSpot exits, EOF also stops the reader.
	if _, err = io.WriteString(input, player+"\n"); err != nil {
		input.Close()
		cmd.Wait()
		return nil, err
	}
	events := make(chan packetEvent, 16)
	go func() {
		defer close(events)
		defer cmd.Wait()
		defer input.Close()
		scan := bufio.NewScanner(output)
		for scan.Scan() {
			var e packetEvent
			if err := json.Unmarshal(scan.Bytes(), &e); err != nil {
				e = packetEvent{Type: "error", Message: "Invalid response from the Albion packet reader."}
			}
			select {
			case events <- e:
			case <-ctx.Done():
				return
			}
			if e.Type == "error" {
				return
			}
		}
	}()
	return events, nil
}

func (e packetEvent) failure() error {
	if e.Type == "error" && e.Message != "" {
		return errors.New(e.Message)
	}
	return errors.New("Albion packet reader stopped. Check Npcap and the .NET 10 x64 runtime, then select Test")
}
