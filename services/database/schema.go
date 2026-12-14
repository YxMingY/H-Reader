package database

import (
	"database/sql"

	"github.com/google/uuid"
)

const schema = `
PRAGMA user_version=2;
CREATE TABLE devices (id TEXT PRIMARY KEY, local INTEGER NOT NULL CHECK(local IN (0,1)));
CREATE UNIQUE INDEX local_device ON devices(local) WHERE local=1;
CREATE TABLE sync_peers (peer_id TEXT NOT NULL, origin_id TEXT NOT NULL, last_seq INTEGER NOT NULL, PRIMARY KEY(peer_id,origin_id));
CREATE TABLE change_log (
 seq INTEGER PRIMARY KEY AUTOINCREMENT,
 change_id TEXT NOT NULL UNIQUE, device_id TEXT NOT NULL REFERENCES devices(id),
 entity TEXT NOT NULL, record_id TEXT NOT NULL, revision INTEGER NOT NULL,
 operation TEXT NOT NULL, changed_ms INTEGER NOT NULL
);
CREATE UNIQUE INDEX record_history ON change_log(entity,record_id,revision);
CREATE TABLE books (hash TEXT PRIMARY KEY CHECK(length(hash)=40), metadata TEXT NOT NULL CHECK(json_valid(metadata)));
CREATE TABLE reading_progress (book_hash TEXT PRIMARY KEY REFERENCES books(hash), page INTEGER NOT NULL CHECK(page>0), updated_at TEXT NOT NULL);
CREATE TABLE chat_sessions (
 key TEXT PRIMARY KEY, book_hash TEXT REFERENCES books(hash), inline INTEGER NOT NULL,
 id TEXT NOT NULL, updated_at TEXT NOT NULL, payload TEXT NOT NULL CHECK(json_valid(payload))
);
CREATE INDEX by_scope ON chat_sessions(book_hash,inline,updated_at DESC);
CREATE TABLE chat_messages (
 id TEXT PRIMARY KEY, session_key TEXT NOT NULL REFERENCES chat_sessions(key) ON DELETE CASCADE,
 position INTEGER NOT NULL, payload TEXT NOT NULL CHECK(json_valid(payload)), UNIQUE(session_key,position)
);
CREATE TABLE chat_states (session_key TEXT PRIMARY KEY REFERENCES chat_sessions(key) ON DELETE CASCADE, payload TEXT NOT NULL CHECK(json_valid(payload)));
CREATE TABLE inline_anchors (session_key TEXT PRIMARY KEY REFERENCES chat_sessions(key) ON DELETE CASCADE, payload TEXT NOT NULL CHECK(json_valid(payload)));
CREATE TABLE assets (hash TEXT PRIMARY KEY CHECK(length(hash)=64), size INTEGER NOT NULL);
CREATE TABLE session_assets (session_key TEXT NOT NULL REFERENCES chat_sessions(key) ON DELETE CASCADE, hash TEXT NOT NULL REFERENCES assets(hash), PRIMARY KEY(session_key,hash));
`

func createSchema(tx *sql.Tx) error {
	if _, err := tx.Exec(schema); err != nil {
		return err
	}
	if _, err := tx.Exec("INSERT INTO devices VALUES(?,1)", uuid.NewString()); err != nil {
		return err
	}
	for _, name := range []string{"notes", "annotations", "highlights"} {
		if _, err := tx.Exec("CREATE TABLE " + name + ` (
 book_hash TEXT NOT NULL REFERENCES books(hash), id TEXT NOT NULL,
 payload TEXT NOT NULL CHECK(json_valid(payload)), PRIMARY KEY(book_hash,id))`); err != nil {
			return err
		}
	}
	return createChangeTriggers(tx, false, false)
}
