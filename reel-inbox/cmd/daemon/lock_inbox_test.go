package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The tele gate reads the newest inbox line's ts and text: the wake's inbox
// message must be a plain JSONL row it can parse.
func TestLockInboxAppendsGateRow(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	sid := "ses_test123"
	lockInbox(sid, "3 reel(s) sent")

	path := filepath.Join(home, ".local/state/opencode/sessions", sid, "inbox.jsonl")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read inbox: %v", err)
	}
	var row struct {
		TS   int64  `json:"ts"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &row); err != nil {
		t.Fatalf("inbox row is not JSON: %v (%q)", err, raw)
	}
	if row.TS == 0 {
		t.Fatalf("row has no ts: %q", raw)
	}
	if row.Text != "doomscroll: 3 reel(s) sent" {
		t.Fatalf("text = %q", row.Text)
	}
}

// No session file content means no inbox to lock: it must stay a no-op.
func TestLockInboxEmptySessionIsNoop(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	lockInbox("", "x")
	if _, err := os.Stat(filepath.Join(home, ".local")); !os.IsNotExist(err) {
		t.Fatalf("expected nothing written, stat err = %v", err)
	}
}
