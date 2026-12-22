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
CREATE INDEX IF NOT EXISTS chats_activity ON chats(last_activity DESC, jid);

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
-- The admin's own messages: "replied" and 30-day counts for the People page, index-only.
CREATE INDEX IF NOT EXISTS messages_chat_from_me ON messages(chat_jid, ts) WHERE from_me = 1;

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

-- Explicit trust labels (admin or agent). No row = default tier.
CREATE TABLE IF NOT EXISTS labels (
  jid    TEXT PRIMARY KEY,
  tier   TEXT NOT NULL,
  source TEXT NOT NULL CHECK (source IN ('admin', 'agent')),
  set_by TEXT NOT NULL,
  reason TEXT NOT NULL DEFAULT '',
  set_at INTEGER NOT NULL
);

-- Temporary raises from agents allowed to expect a number (MCP expect). The JID may not have
-- written yet. While unexpired, a raise lifts the tier to at least its own, unless the JID has a label.
CREATE TABLE IF NOT EXISTS raises (
  jid        TEXT PRIMARY KEY,
  tier       TEXT NOT NULL,
  set_by     TEXT NOT NULL,
  reason     TEXT NOT NULL DEFAULT '',
  expires_at INTEGER NOT NULL              -- unix seconds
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
  revoked_at     INTEGER NOT NULL DEFAULT 0,
  can_promote    INTEGER NOT NULL DEFAULT 0, -- admin opt-in: may raise tiers up to known (MCP promote)
  can_expect     INTEGER NOT NULL DEFAULT 0  -- admin opt-in: may raise a number for a while (MCP expect)
);

-- Webhook delivery state, owned by internal/events.
-- Per agent: a cursor over the outbox, the events waiting to be batched, and the batches.
CREATE TABLE IF NOT EXISTS webhook_cursors (
  agent_id INTEGER PRIMARY KEY,
  seq      INTEGER NOT NULL                -- last outbox seq classified for this agent
);
-- Only events that will ping get a row; the rest are skipped by moving the cursor.
CREATE TABLE IF NOT EXISTS webhook_events (
  agent_id   INTEGER NOT NULL,
  seq        INTEGER NOT NULL,
  message_id INTEGER NOT NULL,
  chat_jid   TEXT NOT NULL,
  class      TEXT NOT NULL,                -- "immediate", "batched", "digest"
  seen_at    INTEGER NOT NULL,             -- unix seconds, when the batcher first saw it
  batch_id   INTEGER NOT NULL DEFAULT 0,   -- 0 = waiting; -1 = nothing left to show after rendering
  PRIMARY KEY (agent_id, seq)
);
CREATE INDEX IF NOT EXISTS webhook_events_waiting ON webhook_events(agent_id, batch_id);
CREATE TABLE IF NOT EXISTS webhook_batches (
  id              INTEGER PRIMARY KEY,
  agent_id        INTEGER NOT NULL,
  created_at      INTEGER NOT NULL,
  kind            TEXT NOT NULL,           -- "immediate", "batched", "digest"
  body            BLOB NOT NULL,           -- the exact JSON posted
  status          TEXT NOT NULL,           -- "pending", "sent", "dropped"
  attempts        INTEGER NOT NULL DEFAULT 0,
  next_attempt_at INTEGER NOT NULL,
  sent_at         INTEGER NOT NULL DEFAULT 0,
  last_error      TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS webhook_batches_due ON webhook_batches(status, next_attempt_at);

CREATE TABLE IF NOT EXISTS audit (
  id     INTEGER PRIMARY KEY,
  at     INTEGER NOT NULL,
  actor  TEXT NOT NULL,
  action TEXT NOT NULL,
  target TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS audit_at ON audit(at);
