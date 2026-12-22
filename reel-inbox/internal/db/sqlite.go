// Package db owns the shared inbox database: schema, WAL setup and the
// queries both the daemon and the MCP server rely on.
package db

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// Item is one stored reel, carousel or post.
type Item struct {
	ID                int64
	TelegramMessageID int64
	SourceURL         string
	MediaType         string
	Author            string
	Caption           string
	Transcript        string
	OCRText           string
	RawMetadataJSON   string
	Status            string
	CreatedAt         string
	ReadAt            sql.NullString
}

const schema = `
CREATE TABLE IF NOT EXISTS inbox_items (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    telegram_message_id INTEGER UNIQUE,
    source_url TEXT NOT NULL,
    media_type TEXT NOT NULL,
    author TEXT,
    caption TEXT,
    transcript TEXT,
    ocr_text TEXT,
    raw_metadata_json TEXT,
    status TEXT NOT NULL DEFAULT 'unread',
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    read_at DATETIME
);
CREATE INDEX IF NOT EXISTS idx_inbox_status ON inbox_items(status);
CREATE INDEX IF NOT EXISTS idx_inbox_source_url ON inbox_items(source_url);
`

// Open opens the inbox database in WAL mode and applies the schema.
func Open(path string) (*sql.DB, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	// One writer keeps SQLITE_BUSY out of the picture; busy_timeout covers
	// the MCP server reading while the daemon writes.
	conn.SetMaxOpenConns(1)
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA synchronous=NORMAL;",
	} {
		if _, err := conn.Exec(pragma); err != nil {
			conn.Close()
			return nil, fmt.Errorf("%s: %w", pragma, err)
		}
	}
	if _, err := conn.Exec(schema); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// Insert stores one extracted item. The same source URL never piles up, and
// a repeated Telegram message id is ignored rather than duplicated. A failed
// attempt is not a duplicate: re-sending the link retries it.
func Insert(conn *sql.DB, item Item) (bool, error) {
	status := item.Status
	if status == "" {
		status = "unread"
	}
	var dup int64
	err := conn.QueryRow(
		`SELECT id FROM inbox_items WHERE source_url = ? AND status != 'failed' LIMIT 1`,
		item.SourceURL).Scan(&dup)
	switch {
	case err == nil:
		return false, nil
	case !errors.Is(err, sql.ErrNoRows):
		return false, err
	}
	res, err := conn.Exec(`
		INSERT INTO inbox_items
			(telegram_message_id, source_url, media_type, author, caption,
			 transcript, ocr_text, raw_metadata_json, status)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		item.TelegramMessageID, item.SourceURL, item.MediaType, item.Author,
		item.Caption, item.Transcript, item.OCRText, item.RawMetadataJSON, status)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Unread returns the oldest unread items first.
func Unread(conn *sql.DB, limit int) ([]Item, error) {
	rows, err := conn.Query(`
		SELECT id, telegram_message_id, source_url, media_type, author,
		       COALESCE(caption, ''), COALESCE(transcript, ''), COALESCE(ocr_text, ''),
		       COALESCE(raw_metadata_json, ''), status, created_at, read_at
		FROM inbox_items WHERE status = 'unread'
		ORDER BY created_at ASC, id ASC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []Item
	for rows.Next() {
		var it Item
		if err := rows.Scan(&it.ID, &it.TelegramMessageID, &it.SourceURL,
			&it.MediaType, &it.Author, &it.Caption, &it.Transcript,
			&it.OCRText, &it.RawMetadataJSON, &it.Status, &it.CreatedAt,
			&it.ReadAt); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

// MarkRead closes items out of the unread queue.
func MarkRead(conn *sql.DB, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`UPDATE inbox_items SET status = 'read', read_at = ? WHERE id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	now := time.Now().UTC().Format("2006-01-02 15:04:05")
	for _, id := range ids {
		if _, err := stmt.Exec(now, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CountUnread is the cheap number behind status replies.
func CountUnread(conn *sql.DB) (int, error) {
	var n int
	err := conn.QueryRow(`SELECT COUNT(*) FROM inbox_items WHERE status = 'unread'`).Scan(&n)
	return n, err
}