package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reel-inbox/internal/db"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// testBot builds a bot backed by a temp SQLite inbox and a wake stub that
// records its argv (NUL separated) instead of injecting anything.
func testBot(t *testing.T) (*bot, *config, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	conn, err := db.Open(filepath.Join(t.TempDir(), "inbox.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { conn.Close() })

	argsPath := filepath.Join(t.TempDir(), "wake-args")
	t.Setenv("WAKE_ARGS_OUT", argsPath)
	wakeBin := filepath.Join(t.TempDir(), "wake.sh")
	if err := os.WriteFile(wakeBin, []byte("#!/bin/sh\nprintf '%s\\0' \"$@\" > \"$WAKE_ARGS_OUT\"\n"), 0o755); err != nil {
		t.Fatalf("write wake stub: %v", err)
	}
	sessFile := filepath.Join(t.TempDir(), "session")
	if err := os.WriteFile(sessFile, []byte("ses_test\n"), 0o644); err != nil {
		t.Fatalf("write session: %v", err)
	}
	cfg := &config{
		allowedID: 7,
		dataDir:   t.TempDir(),
		worker:    "python3",
		wakeBin:   wakeBin,
		wakeSess:  sessFile,
	}
	b := &bot{cfg: cfg, conn: conn, http: &http.Client{Transport: roundTripFunc(
		func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":{}}`)),
				Header:     http.Header{},
			}, nil
		})}}
	return b, cfg, argsPath
}

func wakeArgs(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("wake was not called: %v", err)
	}
	args := strings.Split(string(raw), "\x00")
	return args[:len(args)-1] // trailing separator
}

func seed(t *testing.T, conn *sql.DB, id int64, url string) {
	t.Helper()
	ok, err := db.Insert(conn, db.Item{TelegramMessageID: id, SourceURL: url, MediaType: "reel", Caption: "caption " + url})
	if err != nil || !ok {
		t.Fatalf("seed %s = %v, %v", url, ok, err)
	}
}

func TestHandleSendWithPendingItems(t *testing.T) {
	b, _, argsPath := testBot(t)
	seed(t, b.conn, 1, "https://example.com/a")
	seed(t, b.conn, 2, "https://example.com/b")

	b.handleSend(context.Background(), 5, "")

	args := wakeArgs(t, argsPath)
	if len(args) != 3 || args[1] != "--session" || args[2] != "ses_test" {
		t.Fatalf("argv = %q", args)
	}
	if !strings.Contains(args[0], "Reel inbox: 2 new item(s)") {
		t.Fatalf("payload missing count: %q", args[0])
	}
	for _, url := range []string{"https://example.com/a", "https://example.com/b"} {
		if !strings.Contains(args[0], url) {
			t.Fatalf("payload missing %s: %q", url, args[0])
		}
	}
	if n, err := db.CountUnread(b.conn); err != nil || n != 0 {
		t.Fatalf("unread after send = %d, %v", n, err)
	}
}

func TestHandleSendWithExtraText(t *testing.T) {
	b, _, argsPath := testBot(t)
	seed(t, b.conn, 1, "https://example.com/a")

	b.handleSend(context.Background(), 5, "look at this")

	args := wakeArgs(t, argsPath)
	if !strings.Contains(args[0], "Owner message: look at this") {
		t.Fatalf("extra text missing from payload: %q", args[0])
	}
	if !strings.Contains(args[0], "https://example.com/a") {
		t.Fatalf("pending item missing from payload: %q", args[0])
	}
}

func fakeWorker(t *testing.T, body string) string {
	t.Helper()
	script := `#!/bin/sh
out=""
while [ $# -gt 0 ]; do
  if [ "$1" = "--out" ]; then out="$2"; shift 2; else shift; fi
done
cat > "$out" <<'JSON'
` + body + `
JSON
`
	path := filepath.Join(t.TempDir(), "worker.sh")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write worker: %v", err)
	}
	return path
}

func TestIngestDoesNotNotifyByDefault(t *testing.T) {
	b, cfg, argsPath := testBot(t)
	cfg.worker = fakeWorker(t, `{"url":"https://example.com/r","author":"a","caption":"cap","transcript":"tr","ocr_text":"","media_type":"reel"}`)
	msg := &message{MessageID: 11, Chat: &chat{ID: 5}}

	b.processLink(context.Background(), msg, "https://example.com/r")

	if _, err := os.Stat(argsPath); !os.IsNotExist(err) {
		t.Fatalf("ingest woke the agent: stat err = %v", err)
	}
	items, err := db.Unread(b.conn, 5)
	if err != nil || len(items) != 1 {
		t.Fatalf("unread = %d, %v", len(items), err)
	}
	if items[0].Status != "unread" {
		t.Fatalf("status = %q", items[0].Status)
	}
}

func TestProcessLinkRecordsFailure(t *testing.T) {
	b, cfg, argsPath := testBot(t)
	cfg.worker = filepath.Join(t.TempDir(), "fail.sh")
	if err := os.WriteFile(cfg.worker, []byte("#!/bin/sh\necho 'yt-dlp: boom' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatalf("write failing worker: %v", err)
	}
	msg := &message{MessageID: 12, Chat: &chat{ID: 5}}
	link := "https://example.com/broken"

	b.processLink(context.Background(), msg, link)

	var status, raw string
	if err := b.conn.QueryRow(
		`SELECT status, raw_metadata_json FROM inbox_items WHERE source_url = ?`, link).
		Scan(&status, &raw); err != nil {
		t.Fatalf("failure row missing: %v", err)
	}
	if status != "failed" {
		t.Fatalf("status = %q", status)
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(raw), &meta); err != nil {
		t.Fatalf("metadata = %q: %v", raw, err)
	}
	if !strings.Contains(meta["error"].(string), "boom") {
		t.Fatalf("error detail = %q", meta["error"])
	}
	if _, err := os.Stat(argsPath); !os.IsNotExist(err) {
		t.Fatalf("failure woke the agent: stat err = %v", err)
	}
}

func TestLoadConfigAutoNotifyDefaultsOff(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TELEGRAM_BOT_TOKEN", "test")
	t.Setenv("AUTO_NOTIFY", "")
	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.autoNotify {
		t.Fatal("AUTO_NOTIFY must default to false")
	}
	t.Setenv("AUTO_NOTIFY", "true")
	if cfg, err = loadConfig(); err != nil || !cfg.autoNotify {
		t.Fatalf("AUTO_NOTIFY=true -> %v, %v", cfg, err)
	}
	t.Setenv("AUTO_NOTIFY", "not-a-bool")
	if _, err := loadConfig(); err == nil {
		t.Fatal("expected an error for an invalid AUTO_NOTIFY")
	}
}
