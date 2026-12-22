package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const replayEnabled = "event: message\r\ndata: " + `{"jsonrpc":"2.0","id":1,"result":{"resultType":"complete","structuredContent":{"instantReplayEnabled":true}}}` + "\r\n\r\n"
const replayDisabled = `{"jsonrpc":"2.0","id":1,"result":{"resultType":"complete","structuredContent":{"instantReplayEnabled":false}}}`
const saveAccepted = `{"jsonrpc":"2.0","id":1,"result":{"resultType":"complete","isError":false}}`

func TestNVIDIACommands(t *testing.T) {
	var calls int
	mockHTTP(t, func(r *http.Request) *http.Response {
		calls++
		if r.Method != "POST" || r.URL.String() != "http://127.0.0.1:13508/mcp/" || r.Header.Get("Authorization") != "" {
			t.Fatal("expected an unauthenticated local call", r.Method, r.URL)
		}
		var msg struct {
			ID     int
			Method string
			Params struct {
				Name      string
				Arguments map[string]string
				Meta      map[string]any `json:"_meta"`
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			t.Fatal(err)
		}
		p := msg.Params
		if msg.ID != 1 || msg.Method != "tools/call" || r.Header.Get("Mcp-Method") != msg.Method || r.Header.Get("Mcp-Name") != p.Name ||
			r.Header.Get("MCP-Protocol-Version") != "2026-07-28" || p.Meta["io.modelcontextprotocol/protocolVersion"] != "2026-07-28" {
			t.Fatal("wrong MCP request", msg, r.Header)
		}
		if calls == 1 && p.Name == "nvapp_overlay_get_status" && p.Arguments != nil && len(p.Arguments) == 0 {
			return response(200, ": ping\n\n"+replayEnabled)
		}
		if calls == 2 && p.Name == "nvapp_overlay_capture" && len(p.Arguments) == 1 && p.Arguments["action"] == "save_instant_replay" {
			return response(200, saveAccepted)
		}
		t.Fatal("unexpected command", msg)
		return nil
	})
	if err := checkReplay(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := saveReplay(t.Context()); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatal(calls)
	}
}

func TestNVIDIARejectsIncompleteResponses(t *testing.T) {
	for _, tc := range []struct {
		status     int
		body, want string
	}{
		{403, "", "403"},
		{200, replayDisabled, "Instant Replay is off"},
		{200, saveAccepted, "did not report"},
		{200, `{"id":1,"error":{"message":"access denied"}}`, "access denied"},
		{200, `{"id":1,"result":{"isError":true,"content":[{"type":"text","text":"Overlay is disabled"}]}}`, "Overlay is disabled"},
		{200, `{"id":1,"result":{"resultType":"input_required"}}`, "did not complete"},
		{200, `{"id":8,"result":{"resultType":"complete"}}`, "did not confirm"},
		{200, "data: {", "invalid response"},
		{200, ": keepalive\n\n", "did not respond"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			calls := 0
			mockHTTP(t, func(r *http.Request) *http.Response { calls++; return response(tc.status, tc.body) })
			err := checkReplay(t.Context())
			if calls != 1 || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("calls=%d, err=%v", calls, err)
			}
		})
	}
}
