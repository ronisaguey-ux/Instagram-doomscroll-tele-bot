package db

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func openTest(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := Open(filepath.Join(t.TempDir(), "inbox.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func TestInsertDedupesByURL(t *testing.T) {
	conn := openTest(t)
	first, err := Insert(conn, Item{TelegramMessageID: 1, SourceURL: "https://example.com/reel/1", MediaType: "reel"})
	if err != nil || !first {
		t.Fatalf("first insert = %v, %v", first, err)
	}
	again, err := Insert(conn, Item{TelegramMessageID: 2, SourceURL: "https://example.com/reel/1", MediaType: "reel"})
	if err != nil {
		t.Fatalf("second insert: %v", err)
	}
	if again {
		t.Fatal("same URL was inserted twice")
	}
}

func TestInsertRetriesFailedURL(t *testing.T) {
	conn := openTest(t)
	failed, err := Insert(conn, Item{TelegramMessageID: 1, SourceURL: "https://example.com/x", MediaType: "unknown", Status: "failed"})
	if err != nil || !failed {
		t.Fatalf("failed insert = %v, %v", failed, err)
	}
	retry, err := Insert(conn, Item{TelegramMessageID: 2, SourceURL: "https://example.com/x", MediaType: "reel"})
	if err != nil {
		t.Fatalf("retry insert: %v", err)
	}
	if !retry {
		t.Fatal("a failed URL must be retryable")
	}
}
