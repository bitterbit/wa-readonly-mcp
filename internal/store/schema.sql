-- app.db schema, version 1. The store owns it; changes go through the lead.
-- WhatsApp session keys live in a separate file (wa.db) owned by whatsmeow.

CREATE TABLE IF NOT EXISTS kv (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS chats (
  jid           TEXT PRIMARY KEY,
  name          TEXT NOT NULL DEFAULT '',
  is_group      INTEGER NOT NULL DEFAULT 0,
  created_by_me INTEGER NOT NULL DEFAULT 0,
  muted         INTEGER NOT NULL DEFAULT 0,
  archived      INTEGER NOT NULL DEFAULT 0,
  first_seen    INTEGER NOT NULL,          -- unix seconds
  last_activity INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS contacts (
  jid           TEXT PRIMARY KEY,
  saved_name    TEXT NOT NULL DEFAULT '',
  push_name     TEXT NOT NULL DEFAULT '',
  business_name TEXT NOT NULL DEFAULT '',
  first_seen    INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS group_members (
  group_jid  TEXT NOT NULL,
  member_jid TEXT NOT NULL,
  PRIMARY KEY (group_jid, member_jid)
);
CREATE INDEX IF NOT EXISTS group_members_member ON group_members(member_jid);

CREATE TABLE IF NOT EXISTS messages (
  id          INTEGER PRIMARY KEY,
  chat_jid    TEXT NOT NULL,
  wa_id       TEXT NOT NULL,
  sender_jid  TEXT NOT NULL,
  from_me     INTEGER NOT NULL DEFAULT 0,
  ts          INTEGER NOT NULL,            -- unix seconds
  kind        TEXT NOT NULL,
  text        TEXT NOT NULL DEFAULT '',
  media       TEXT,                        -- JSON model.MediaRef, NULL if none
  reply_to_wa TEXT NOT NULL DEFAULT '',
  mentions_me INTEGER NOT NULL DEFAULT 0,
  edited_at   INTEGER NOT NULL DEFAULT 0,
  deleted_at  INTEGER NOT NULL DEFAULT 0,
  UNIQUE (chat_jid, wa_id)
);
CREATE INDEX IF NOT EXISTS messages_chat_ts ON messages(chat_jid, ts);
CREATE INDEX IF NOT EXISTS messages_sender ON messages(sender_jid, ts);

CREATE VIRTUAL TABLE IF NOT EXISTS messages_fts USING fts5(
  text, content='messages', content_rowid='id', tokenize='unicode61 remove_diacritics 2'
);
CREATE TRIGGER IF NOT EXISTS messages_ai AFTER INSERT ON messages BEGIN
  INSERT INTO messages_fts(rowid, text) VALUES (new.id, new.text);
END;
CREATE TRIGGER IF NOT EXISTS messages_ad AFTER DELETE ON messages BEGIN
  INSERT INTO messages_fts(messages_fts, rowid, text) VALUES ('delete', old.id, old.text);
END;
CREATE TRIGGER IF NOT EXISTS messages_au AFTER UPDATE OF text ON messages BEGIN
  INSERT INTO messages_fts(messages_fts, rowid, text) VALUES ('delete', old.id, old.text);
  INSERT INTO messages_fts(rowid, text) VALUES (new.id, new.text);
END;

-- Persistent outbox: one row per stored message, edit or delete. seq is the cursor.
CREATE TABLE IF NOT EXISTS events (
  seq        INTEGER PRIMARY KEY AUTOINCREMENT,
  kind       TEXT NOT NULL,
  chat_jid   TEXT NOT NULL,
  message_id INTEGER NOT NULL,
  at         INTEGER NOT NULL
);

-- Explicit trust labels (owner or agent). No row = default tier.
CREATE TABLE IF NOT EXISTS labels (
  jid    TEXT PRIMARY KEY,
  tier   TEXT NOT NULL,
  source TEXT NOT NULL CHECK (source IN ('owner', 'agent')),
  set_by TEXT NOT NULL,
  reason TEXT NOT NULL DEFAULT '',
  set_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS notes (
  id   INTEGER PRIMARY KEY,
  jid  TEXT NOT NULL,
  text TEXT NOT NULL,
  by   TEXT NOT NULL,
  at   INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS notes_jid ON notes(jid);

CREATE TABLE IF NOT EXISTS agents (
  id             INTEGER PRIMARY KEY,
  name           TEXT NOT NULL UNIQUE,
  token_hash     TEXT NOT NULL UNIQUE,     -- hex sha256 of the token
  min_tier       TEXT NOT NULL,
  excluded_chats TEXT NOT NULL DEFAULT '[]', -- JSON array of JIDs
  webhook_url    TEXT NOT NULL DEFAULT '',
  webhook_secret TEXT NOT NULL DEFAULT '',
  created_at     INTEGER NOT NULL,
  revoked_at     INTEGER NOT NULL DEFAULT 0
);

-- Webhook delivery state, owned by internal/events.
-- An event is "handled" for an agent once it's in a batch (sent, pending or dropped).
CREATE TABLE IF NOT EXISTS webhook_batches (
  id              INTEGER PRIMARY KEY,
  agent_id        INTEGER NOT NULL,
  created_at      INTEGER NOT NULL,
  kind            TEXT NOT NULL,           -- "immediate", "batched", "digest", "test"
  body            BLOB NOT NULL,           -- the exact JSON posted
  status          TEXT NOT NULL,           -- "pending", "sent", "dropped"
  attempts        INTEGER NOT NULL DEFAULT 0,
  next_attempt_at INTEGER NOT NULL,
  last_error      TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS webhook_batches_due ON webhook_batches(status, next_attempt_at);
CREATE TABLE IF NOT EXISTS webhook_batch_events (
  agent_id INTEGER NOT NULL,
  seq      INTEGER NOT NULL,
  batch_id INTEGER NOT NULL,
  PRIMARY KEY (agent_id, seq)
);

CREATE TABLE IF NOT EXISTS audit (
  id     INTEGER PRIMARY KEY,
  at     INTEGER NOT NULL,
  actor  TEXT NOT NULL,
  action TEXT NOT NULL,
  target TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS audit_at ON audit(at);
