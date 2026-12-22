package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// NVIDIA App's local MCP server. The 2026-07-28 protocol carries all
// metadata in one request. A save is never retried, even on a timeout.
const nvidiaURL = "http://127.0.0.1:13508/mcp/"

var errReplayOff = errors.New("Instant Replay is off. Turn it on in NVIDIA Overlay")

type overlayResult struct {
	ResultType        string
	IsError           bool
	Content           []struct{ Type, Text string }
	StructuredContent struct{ InstantReplayEnabled *bool }
}

func readOverlayResult(body io.Reader) (overlayResult, error) {
	var reply struct {
		ID     int
		Error  *struct{ Message string }
		Result *overlayResult
	}
	// The overlay returns a single JSON-RPC response, either directly or
	// as a data line in an HTTP event stream. Ignore keepalives.
	s := bufio.NewScanner(io.LimitReader(body, 64<<10))
	for s.Scan() {
		line := bytes.TrimSpace(s.Bytes())
		if !bytes.HasPrefix(line, []byte("data:")) && !bytes.HasPrefix(line, []byte("{")) {
			continue
		}
		if err := json.Unmarshal(bytes.TrimPrefix(line, []byte("data:")), &reply); err != nil {
			return overlayResult{}, errors.New("NVIDIA App sent an invalid response")
		}
		if reply.Error != nil {
			return overlayResult{}, fmt.Errorf("NVIDIA App: %s", reply.Error.Message)
		}
		if reply.ID != 1 || reply.Result == nil {
			return overlayResult{}, errors.New("NVIDIA App did not confirm the command")
		}
		if reply.Result.IsError {
			for _, c := range reply.Result.Content {
				if c.Type == "text" && strings.TrimSpace(c.Text) != "" {
					return overlayResult{}, fmt.Errorf("NVIDIA App: %s", c.Text)
				}
			}
			return overlayResult{}, errors.New("NVIDIA App rejected the command")
		}
		if reply.Result.ResultType != "complete" {
			return overlayResult{}, errors.New("NVIDIA App did not complete the command. Check local MCP access")
		}
		return *reply.Result, nil
	}
	return overlayResult{}, errors.New("NVIDIA App did not respond")
}

func overlayCommand(ctx context.Context, name string, args map[string]string) (overlayResult, error) {
	const version = "2026-07-28"
	body := map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{
			"name": name, "arguments": args,
			"_meta": map[string]any{
				"io.modelcontextprotocol/protocolVersion":    version,
				"io.modelcontextprotocol/clientInfo":         map[string]string{"name": "GSpot", "version": "1"},
				"io.modelcontextprotocol/clientCapabilities": struct{}{},
			},
		},
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, nvidiaURL, jsonBody(body))
	if err != nil {
		return overlayResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", version)
	req.Header.Set("Mcp-Method", "tools/call")
	req.Header.Set("Mcp-Name", name)
	res, err := client.Do(req)
	if err != nil {
		return overlayResult{}, fmt.Errorf("check NVIDIA App's local MCP server on port 13508: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return overlayResult{}, fmt.Errorf("NVIDIA App returned HTTP %d. Check MCP access and the in-game overlay", res.StatusCode)
	}
	return readOverlayResult(res.Body)
}

func checkReplay(ctx context.Context) error {
	reply, err := overlayCommand(ctx, "nvapp_overlay_get_status", map[string]string{})
	if err != nil {
		return err
	}
	enabled := reply.StructuredContent.InstantReplayEnabled
	if enabled == nil {
		return errors.New("NVIDIA App did not report Instant Replay status")
	}
	if !*enabled {
		return errReplayOff
	}
	return nil
}

func saveReplay(ctx context.Context) error {
	_, err := overlayCommand(ctx, "nvapp_overlay_capture", map[string]string{"action": "save_instant_replay"})
	return err
}
