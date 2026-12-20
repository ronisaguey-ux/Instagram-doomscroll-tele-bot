// Smoke test: insert a mock row, then drive the built MCP server over stdio
// exactly as an agent would, asserting list_unread_reels and read_reel_item.
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { DatabaseSync } from "node:sqlite";

const dir = mkdtempSync(path.join(tmpdir(), "reel-mcp-"));
const dbPath = path.join(dir, "inbox.db");
const seed = new DatabaseSync(dbPath);
seed.exec("PRAGMA journal_mode=WAL;");
seed.exec(`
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
);`);
seed
  .prepare(
    `INSERT INTO inbox_items
       (telegram_message_id, source_url, media_type, author, caption, transcript, ocr_text, status)
     VALUES (?, ?, ?, ?, ?, ?, ?, 'unread')`,
  )
  .run(1, "https://instagram.com/p/mock", "reel", "someone", "mock caption", "spoken words", "on-screen text");
seed.close();

const child = spawn(process.execPath, ["--experimental-sqlite", path.resolve("dist/index.js")], {
  env: { ...process.env, REEL_INBOX_DB: dbPath },
  stdio: ["pipe", "pipe", "inherit"],
});

let buffer = "";
let nextId = 1;
const pending = new Map();
child.stdout.on("data", (chunk) => {
  buffer += chunk;
  let newline;
  while ((newline = buffer.indexOf("\n")) >= 0) {
    const line = buffer.slice(0, newline).trim();
    buffer = buffer.slice(newline + 1);
    if (!line) continue;
    const message = JSON.parse(line);
    const resolve = pending.get(message.id);
    if (resolve) {
      pending.delete(message.id);
      resolve(message);
    }
  }
});

function request(method, params) {
  const id = nextId++;
  return new Promise((resolve) => {
    pending.set(id, resolve);
    child.stdin.write(JSON.stringify({ jsonrpc: "2.0", id, method, params }) + "\n");
  });
}

function notify(method, params) {
  child.stdin.write(JSON.stringify({ jsonrpc: "2.0", method, params }) + "\n");
}

try {
  const init = await request("initialize", {
    protocolVersion: "2024-11-05",
    capabilities: {},
    clientInfo: { name: "smoke", version: "0" },
  });
  assert.ok(init.result?.serverInfo, "initialize answered");
  notify("notifications/initialized", {});

  const tools = await request("tools/list", {});
  const names = tools.result.tools.map((tool) => tool.name).sort();
  assert.deepEqual(names, ["list_unread_reels", "mark_reels_read", "read_reel_item", "search_reel_inbox"]);

  const unread = await request("tools/call", { name: "list_unread_reels", arguments: {} });
  const listed = JSON.parse(unread.result.content[0].text);
  assert.equal(listed.length, 1);
  assert.equal(listed[0].source_url, "https://instagram.com/p/mock");
  assert.equal(listed[0].preview, "mock caption");

  const read = await request("tools/call", { name: "read_reel_item", arguments: { id: 1 } });
  const text = read.result.content[0].text;
  assert.match(text, /<untrusted_social_media_content>/);
  assert.match(text, /spoken words/);
  assert.match(text, /on-screen text/);

  const check = new DatabaseSync(dbPath);
  const row = check.prepare("SELECT status, read_at FROM inbox_items WHERE id = 1").get();
  check.close();
  assert.equal(row.status, "read");
  assert.ok(row.read_at, "read_at stamped");

  console.log("smoke ok: list_unread_reels + read_reel_item");
} finally {
  child.kill();
  rmSync(dir, { recursive: true, force: true });
}