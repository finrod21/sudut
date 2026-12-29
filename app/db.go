package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	db                *sql.DB
	dbPath            string
	uploadsDir        string
	backupsDir        string
	storageLimitBytes int64
}

func (s *Store) usedStorageBytes() int64 {
	var total int64
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(size_bytes), 0) FROM files`).Scan(&total)
	return total
}

func openStore(dbPath string) (*Store, error) {
	absDB, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, err
	}
	baseDir := filepath.Dir(absDB)
	uploadsDir := filepath.Join(baseDir, "uploads")
	backupsDir := filepath.Join(baseDir, "backups")
	for _, d := range []string{baseDir, uploadsDir, backupsDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			return nil, err
		}
	}

	db, err := sql.Open("sqlite", absDB)
	if err != nil {
		return nil, err
	}
	// SQLite works best with a single writer connection.
	db.SetMaxOpenConns(1)

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
		"PRAGMA synchronous=NORMAL;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("pragma %s: %w", p, err)
		}
	}

	s := &Store{
		db:         db,
		dbPath:     absDB,
		uploadsDir: uploadsDir,
		backupsDir: backupsDir,
	}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) hasColumn(table, col string) (bool, error) {
	rows, err := s.db.Query(fmt.Sprintf(`PRAGMA table_info(%s);`, table))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == col {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Store) ensureColumn(table, col, def string) error {
	ok, err := s.hasColumn(table, col)
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	_, err = s.db.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s;`, table, col, def))
	return err
}

func (s *Store) migrate() error {
	baseSchema := `
CREATE TABLE IF NOT EXISTS settings (
	key        TEXT PRIMARY KEY,
	value      TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
	token      TEXT PRIMARY KEY,
	created_at TEXT NOT NULL,
	expires_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS clips (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	title       TEXT NOT NULL DEFAULT '',
	content     TEXT NOT NULL,
	kind        TEXT NOT NULL DEFAULT 'text',
	tags        TEXT NOT NULL DEFAULT '',
	pinned      INTEGER NOT NULL DEFAULT 0,
	is_secret   INTEGER NOT NULL DEFAULT 0,
	copy_count  INTEGER NOT NULL DEFAULT 0,
	last_copied TEXT NOT NULL DEFAULT '',
	created_at  TEXT NOT NULL,
	updated_at  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS notes (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	note_date  TEXT NOT NULL,
	title      TEXT NOT NULL DEFAULT '',
	body       TEXT NOT NULL,
	tags       TEXT NOT NULL DEFAULT '',
	mood       TEXT NOT NULL DEFAULT '',
	energy     INTEGER NOT NULL DEFAULT 0,
	pinned     INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_notes_date ON notes(note_date DESC);

CREATE TABLE IF NOT EXISTS people (
	id                INTEGER PRIMARY KEY AUTOINCREMENT,
	name              TEXT NOT NULL,
	nickname          TEXT NOT NULL DEFAULT '',
	relation          TEXT NOT NULL DEFAULT 'friend',
	contact           TEXT NOT NULL DEFAULT '',
	company           TEXT NOT NULL DEFAULT '',
	role              TEXT NOT NULL DEFAULT '',
	location          TEXT NOT NULL DEFAULT '',
	how_met           TEXT NOT NULL DEFAULT '',
	birthday          TEXT NOT NULL DEFAULT '',
	tags              TEXT NOT NULL DEFAULT '',
	likes             TEXT NOT NULL DEFAULT '',
	dislikes          TEXT NOT NULL DEFAULT '',
	allergies         TEXT NOT NULL DEFAULT '',
	notes             TEXT NOT NULL DEFAULT '',
	last_talked       TEXT NOT NULL DEFAULT '',
	touch_every_days  INTEGER NOT NULL DEFAULT 0,
	avatar_color      TEXT NOT NULL DEFAULT '',
	avatar_file_id    INTEGER,
	pinned            INTEGER NOT NULL DEFAULT 0,
	created_at        TEXT NOT NULL,
	updated_at        TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS person_contacts (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	person_id  INTEGER NOT NULL REFERENCES people(id) ON DELETE CASCADE,
	label      TEXT NOT NULL DEFAULT 'phone',
	value      TEXT NOT NULL,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_person_contacts_person ON person_contacts(person_id);

CREATE TABLE IF NOT EXISTS relationships (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	person_id  INTEGER NOT NULL REFERENCES people(id) ON DELETE CASCADE,
	related_id INTEGER NOT NULL REFERENCES people(id) ON DELETE CASCADE,
	kind       TEXT NOT NULL DEFAULT 'friend',
	notes      TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	CHECK (person_id != related_id)
);
CREATE INDEX IF NOT EXISTS idx_relationships_person ON relationships(person_id);
CREATE INDEX IF NOT EXISTS idx_relationships_related ON relationships(related_id);

CREATE TABLE IF NOT EXISTS interactions (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	person_id   INTEGER NOT NULL REFERENCES people(id) ON DELETE CASCADE,
	kind        TEXT NOT NULL DEFAULT 'chat',
	happened_on TEXT NOT NULL,
	mood        TEXT NOT NULL DEFAULT '',
	summary     TEXT NOT NULL,
	created_at  TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_interactions_person ON interactions(person_id, happened_on DESC);

CREATE TABLE IF NOT EXISTS gifts (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	person_id  INTEGER NOT NULL REFERENCES people(id) ON DELETE CASCADE,
	name       TEXT NOT NULL,
	status     TEXT NOT NULL DEFAULT 'idea',
	price      REAL NOT NULL DEFAULT 0,
	currency   TEXT NOT NULL DEFAULT 'IDR',
	url        TEXT NOT NULL DEFAULT '',
	notes      TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_gifts_person ON gifts(person_id);

CREATE TABLE IF NOT EXISTS debts (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	person_id   INTEGER NOT NULL REFERENCES people(id) ON DELETE CASCADE,
	direction   TEXT NOT NULL DEFAULT 'lent',
	amount      REAL NOT NULL DEFAULT 0,
	currency    TEXT NOT NULL DEFAULT 'IDR',
	reason      TEXT NOT NULL DEFAULT '',
	happened_on TEXT NOT NULL,
	settled     INTEGER NOT NULL DEFAULT 0,
	settled_at  TEXT NOT NULL DEFAULT '',
	created_at  TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_debts_person ON debts(person_id, settled);

CREATE TABLE IF NOT EXISTS important_dates (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	person_id  INTEGER NOT NULL REFERENCES people(id) ON DELETE CASCADE,
	label      TEXT NOT NULL,
	date_value TEXT NOT NULL,
	recurring  INTEGER NOT NULL DEFAULT 1,
	notes      TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_dates_person ON important_dates(person_id);

CREATE TABLE IF NOT EXISTS tasks (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	title      TEXT NOT NULL,
	notes      TEXT NOT NULL DEFAULT '',
	due_date   TEXT NOT NULL DEFAULT '',
	priority   TEXT NOT NULL DEFAULT 'normal',
	recurrence TEXT NOT NULL DEFAULT 'none',
	person_id  INTEGER REFERENCES people(id) ON DELETE SET NULL,
	done       INTEGER NOT NULL DEFAULT 0,
	done_at    TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_tasks_done_due ON tasks(done, due_date);

CREATE TABLE IF NOT EXISTS habits (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	name       TEXT NOT NULL,
	icon       TEXT NOT NULL DEFAULT '●',
	color      TEXT NOT NULL DEFAULT '#58a6ff',
	archived   INTEGER NOT NULL DEFAULT 0,
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS habit_logs (
	habit_id  INTEGER NOT NULL REFERENCES habits(id) ON DELETE CASCADE,
	log_date  TEXT NOT NULL,
	done_at   TEXT NOT NULL,
	PRIMARY KEY (habit_id, log_date)
);

CREATE TABLE IF NOT EXISTS files (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	orig_name   TEXT NOT NULL,
	stored_name TEXT NOT NULL UNIQUE,
	mime_type   TEXT NOT NULL DEFAULT 'application/octet-stream',
	size_bytes  INTEGER NOT NULL DEFAULT 0,
	entity_type TEXT NOT NULL DEFAULT 'inbox',
	entity_id   INTEGER NOT NULL DEFAULT 0,
	notes       TEXT NOT NULL DEFAULT '',
	created_at  TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_files_entity ON files(entity_type, entity_id);

CREATE TABLE IF NOT EXISTS money_tx (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	tx_date    TEXT NOT NULL,
	kind       TEXT NOT NULL DEFAULT 'expense',
	amount     REAL NOT NULL DEFAULT 0,
	currency   TEXT NOT NULL DEFAULT 'IDR',
	category   TEXT NOT NULL DEFAULT 'General',
	account    TEXT NOT NULL DEFAULT 'Cash',
	note       TEXT NOT NULL DEFAULT '',
	person_id  INTEGER REFERENCES people(id) ON DELETE SET NULL,
	tags       TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_money_date ON money_tx(tx_date DESC);

CREATE TABLE IF NOT EXISTS api_tokens (
	id               INTEGER PRIMARY KEY AUTOINCREMENT,
	name             TEXT NOT NULL,
	token_hash       TEXT NOT NULL UNIQUE,
	prefix           TEXT NOT NULL,
	scopes           TEXT NOT NULL DEFAULT 'full',
	allowed_room_ids TEXT NOT NULL DEFAULT '',
	is_bot           INTEGER NOT NULL DEFAULT 1,
	last_used        TEXT NOT NULL DEFAULT '',
	created_at       TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS agent_audit (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	token_id    INTEGER NOT NULL DEFAULT 0,
	token_name  TEXT NOT NULL DEFAULT '',
	action      TEXT NOT NULL,
	target_type TEXT NOT NULL DEFAULT '',
	target_id   INTEGER NOT NULL DEFAULT 0,
	created_at  TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_agent_audit_id ON agent_audit(id DESC);

CREATE TABLE IF NOT EXISTS qr_codes (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	title      TEXT NOT NULL,
	payload    TEXT NOT NULL DEFAULT '',
	kind       TEXT NOT NULL DEFAULT 'parking',
	expires_on TEXT NOT NULL DEFAULT '',
	notes      TEXT NOT NULL DEFAULT '',
	file_id    INTEGER REFERENCES files(id) ON DELETE SET NULL,
	pinned     INTEGER NOT NULL DEFAULT 0,
	used       INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_qr_used_kind ON qr_codes(used, kind);

CREATE TABLE IF NOT EXISTS subscriptions (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	name           TEXT NOT NULL,
	amount         REAL NOT NULL DEFAULT 0,
	currency       TEXT NOT NULL DEFAULT 'IDR',
	cycle          TEXT NOT NULL DEFAULT 'monthly',
	next_due       TEXT NOT NULL DEFAULT '',
	category       TEXT NOT NULL DEFAULT 'Bills',
	account        TEXT NOT NULL DEFAULT 'Bank',
	auto_log_money INTEGER NOT NULL DEFAULT 1,
	auto_debet     INTEGER NOT NULL DEFAULT 0,
	active         INTEGER NOT NULL DEFAULT 1,
	url            TEXT NOT NULL DEFAULT '',
	notes          TEXT NOT NULL DEFAULT '',
	created_at     TEXT NOT NULL,
	updated_at     TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_subs_due ON subscriptions(active, next_due);

CREATE TABLE IF NOT EXISTS bookmarks (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	url         TEXT NOT NULL,
	title       TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	tags        TEXT NOT NULL DEFAULT '',
	read        INTEGER NOT NULL DEFAULT 0,
	pinned      INTEGER NOT NULL DEFAULT 0,
	created_at  TEXT NOT NULL,
	updated_at  TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_bookmarks_read ON bookmarks(read, updated_at DESC);

CREATE TABLE IF NOT EXISTS limit_events (
	id       INTEGER PRIMARY KEY AUTOINCREMENT,
	kind     TEXT NOT NULL,
	action   TEXT NOT NULL,
	at       TEXT NOT NULL,
	reset_at TEXT NOT NULL DEFAULT '',
	note     TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_limit_events_at ON limit_events(at DESC);

CREATE TABLE IF NOT EXISTS chat_rooms (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	name       TEXT NOT NULL UNIQUE,
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS chat_messages (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	room_id    INTEGER NOT NULL REFERENCES chat_rooms(id) ON DELETE CASCADE,
	sender     TEXT NOT NULL DEFAULT 'Me',
	body       TEXT NOT NULL DEFAULT '',
	file_id    INTEGER REFERENCES files(id) ON DELETE SET NULL,
	pinned     INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_chat_msg_room ON chat_messages(room_id, id DESC);

CREATE TABLE IF NOT EXISTS chat_shares (
	id           INTEGER PRIMARY KEY AUTOINCREMENT,
	room_id      INTEGER NOT NULL REFERENCES chat_rooms(id) ON DELETE CASCADE,
	token_hash   TEXT NOT NULL UNIQUE,
	label        TEXT NOT NULL DEFAULT '',
	pass_hash    TEXT NOT NULL DEFAULT '',
	allow_media  INTEGER NOT NULL DEFAULT 1,
	person_id    INTEGER,
	bound_name   TEXT NOT NULL DEFAULT '',
	require_name INTEGER NOT NULL DEFAULT 1,
	expires_at   TEXT NOT NULL DEFAULT '',
	revoked      INTEGER NOT NULL DEFAULT 0,
	created_at   TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_chat_shares_room ON chat_shares(room_id);

CREATE TABLE IF NOT EXISTS friend_invites (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	token_hash  TEXT NOT NULL UNIQUE,
	label       TEXT NOT NULL DEFAULT '',
	pass_hash   TEXT NOT NULL DEFAULT '',
	allow_media INTEGER NOT NULL DEFAULT 1,
	max_uses    INTEGER NOT NULL DEFAULT 1,
	used_count  INTEGER NOT NULL DEFAULT 0,
	expires_at  TEXT NOT NULL DEFAULT '',
	revoked     INTEGER NOT NULL DEFAULT 0,
	created_at  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS task_shares (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	task_id        INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
	token_hash     TEXT NOT NULL UNIQUE,
	label          TEXT NOT NULL DEFAULT '',
	allow_edit     INTEGER NOT NULL DEFAULT 0,
	expires_at     TEXT NOT NULL DEFAULT '',
	revoked        INTEGER NOT NULL DEFAULT 0,
	last_edited_by TEXT NOT NULL DEFAULT '',
	last_edited_at TEXT NOT NULL DEFAULT '',
	created_at     TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_task_shares_task ON task_shares(task_id);

CREATE TABLE IF NOT EXISTS item_shares (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	item_type      TEXT NOT NULL,
	item_id        INTEGER NOT NULL,
	token_hash     TEXT NOT NULL UNIQUE,
	label          TEXT NOT NULL DEFAULT '',
	allow_edit     INTEGER NOT NULL DEFAULT 0,
	expires_at     TEXT NOT NULL DEFAULT '',
	revoked        INTEGER NOT NULL DEFAULT 0,
	last_edited_by TEXT NOT NULL DEFAULT '',
	last_edited_at TEXT NOT NULL DEFAULT '',
	created_at     TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_item_shares_target ON item_shares(item_type, item_id);

CREATE TABLE IF NOT EXISTS file_shares (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	file_id        INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
	token_hash     TEXT NOT NULL UNIQUE,
	label          TEXT NOT NULL DEFAULT '',
	pass_hash      TEXT NOT NULL DEFAULT '',
	max_downloads  INTEGER NOT NULL DEFAULT 0,
	download_count INTEGER NOT NULL DEFAULT 0,
	expires_at     TEXT NOT NULL DEFAULT '',
	revoked        INTEGER NOT NULL DEFAULT 0,
	created_at     TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_file_shares_file ON file_shares(file_id);

CREATE TABLE IF NOT EXISTS chat_reactions (
	message_id INTEGER NOT NULL REFERENCES chat_messages(id) ON DELETE CASCADE,
	emoji      TEXT NOT NULL,
	actor      TEXT NOT NULL,
	created_at TEXT NOT NULL,
	PRIMARY KEY (message_id, emoji, actor)
);
CREATE INDEX IF NOT EXISTS idx_chat_react_msg ON chat_reactions(message_id);

CREATE TABLE IF NOT EXISTS chat_read_state (
	room_id      INTEGER NOT NULL REFERENCES chat_rooms(id) ON DELETE CASCADE,
	actor        TEXT NOT NULL,
	last_read_id INTEGER NOT NULL DEFAULT 0,
	updated_at   TEXT NOT NULL,
	PRIMARY KEY (room_id, actor)
);

CREATE TABLE IF NOT EXISTS wishlist_items (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	title       TEXT NOT NULL,
	url         TEXT NOT NULL DEFAULT '',
	price_hint  TEXT NOT NULL DEFAULT '',
	notes       TEXT NOT NULL DEFAULT '',
	reserved_by TEXT NOT NULL DEFAULT '',
	reserved_at TEXT NOT NULL DEFAULT '',
	created_at  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS card_shares (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	token_hash    TEXT NOT NULL UNIQUE,
	display_name  TEXT NOT NULL DEFAULT '',
	bio           TEXT NOT NULL DEFAULT '',
	birthday      TEXT NOT NULL DEFAULT '',
	likes         TEXT NOT NULL DEFAULT '',
	dislikes      TEXT NOT NULL DEFAULT '',
	allergies     TEXT NOT NULL DEFAULT '',
	show_wishlist INTEGER NOT NULL DEFAULT 1,
	hide_reserver INTEGER NOT NULL DEFAULT 1,
	pass_hash     TEXT NOT NULL DEFAULT '',
	expires_at    TEXT NOT NULL DEFAULT '',
	revoked       INTEGER NOT NULL DEFAULT 0,
	created_at    TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS drop_boxes (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	token_hash  TEXT NOT NULL UNIQUE,
	label       TEXT NOT NULL DEFAULT '',
	pass_hash   TEXT NOT NULL DEFAULT '',
	allow_files INTEGER NOT NULL DEFAULT 1,
	max_items   INTEGER NOT NULL DEFAULT 10,
	used_count  INTEGER NOT NULL DEFAULT 0,
	expires_at  TEXT NOT NULL DEFAULT '',
	revoked     INTEGER NOT NULL DEFAULT 0,
	created_at  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS push_subs (
	endpoint   TEXT PRIMARY KEY,
	p256dh     TEXT NOT NULL,
	auth       TEXT NOT NULL,
	label      TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS peer_nodes (
	id               INTEGER PRIMARY KEY AUTOINCREMENT,
	name             TEXT NOT NULL DEFAULT '',
	remote_url       TEXT NOT NULL DEFAULT '',
	remote_token     TEXT NOT NULL DEFAULT '',
	local_token_hash TEXT NOT NULL UNIQUE,
	shared_secret    TEXT NOT NULL,
	person_id        INTEGER,
	room_id          INTEGER,
	birthday         TEXT NOT NULL DEFAULT '',
	bio              TEXT NOT NULL DEFAULT '',
	likes            TEXT NOT NULL DEFAULT '',
	dislikes         TEXT NOT NULL DEFAULT '',
	last_seen_at     TEXT NOT NULL DEFAULT '',
	status           TEXT NOT NULL DEFAULT 'pending',
	created_at       TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS peer_outbox (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	peer_id       INTEGER NOT NULL REFERENCES peer_nodes(id) ON DELETE CASCADE,
	event_uuid    TEXT NOT NULL UNIQUE,
	kind          TEXT NOT NULL,
	payload_json  TEXT NOT NULL,
	attempts      INTEGER NOT NULL DEFAULT 0,
	next_retry_at TEXT NOT NULL DEFAULT '',
	sent_at       TEXT NOT NULL DEFAULT '',
	last_error    TEXT NOT NULL DEFAULT '',
	created_at    TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_peer_outbox_pending ON peer_outbox(sent_at, next_retry_at);
`
	if _, err := s.db.Exec(baseSchema); err != nil {
		return err
	}
	if err := s.ensureDefaultChatRoom(); err != nil {
		return err
	}

	// Non-destructive v1 -> v2 column upgrades
	alters := [][3]string{
		{"clips", "is_secret", "INTEGER NOT NULL DEFAULT 0"},
		{"clips", "copy_count", "INTEGER NOT NULL DEFAULT 0"},
		{"clips", "last_copied", "TEXT NOT NULL DEFAULT ''"},
		{"notes", "mood", "TEXT NOT NULL DEFAULT ''"},
		{"notes", "energy", "INTEGER NOT NULL DEFAULT 0"},
		{"people", "nickname", "TEXT NOT NULL DEFAULT ''"},
		{"people", "company", "TEXT NOT NULL DEFAULT ''"},
		{"people", "role", "TEXT NOT NULL DEFAULT ''"},
		{"people", "location", "TEXT NOT NULL DEFAULT ''"},
		{"people", "how_met", "TEXT NOT NULL DEFAULT ''"},
		{"people", "likes", "TEXT NOT NULL DEFAULT ''"},
		{"people", "dislikes", "TEXT NOT NULL DEFAULT ''"},
		{"people", "allergies", "TEXT NOT NULL DEFAULT ''"},
		{"people", "touch_every_days", "INTEGER NOT NULL DEFAULT 0"},
		{"people", "avatar_color", "TEXT NOT NULL DEFAULT ''"},
		{"people", "avatar_file_id", "INTEGER"},
		{"interactions", "mood", "TEXT NOT NULL DEFAULT ''"},
		{"tasks", "recurrence", "TEXT NOT NULL DEFAULT 'none'"},
		{"subscriptions", "auto_debet", "INTEGER NOT NULL DEFAULT 0"},
		{"chat_shares", "person_id", "INTEGER"},
		{"chat_shares", "bound_name", "TEXT NOT NULL DEFAULT ''"},
		{"chat_shares", "require_name", "INTEGER NOT NULL DEFAULT 1"},
		{"chat_messages", "reply_to_id", "INTEGER"},
		{"chat_messages", "expires_at", "TEXT NOT NULL DEFAULT ''"},
		{"chat_messages", "burn_after_read", "INTEGER NOT NULL DEFAULT 0"},
		{"chat_messages", "peer_uuid", "TEXT NOT NULL DEFAULT ''"},
		{"chat_rooms", "bg_file_id", "INTEGER"},
		{"chat_rooms", "bg_dim", "TEXT NOT NULL DEFAULT '0.65'"},
		{"chat_rooms", "ttl_seconds", "INTEGER NOT NULL DEFAULT 0"},
		{"chat_rooms", "archived", "INTEGER NOT NULL DEFAULT 0"},
		{"chat_rooms", "webhook_url", "TEXT NOT NULL DEFAULT ''"},
		{"chat_rooms", "webhook_secret", "TEXT NOT NULL DEFAULT ''"},
		{"chat_rooms", "webhook_mention", "TEXT NOT NULL DEFAULT ''"},
		{"clips", "handle", "TEXT NOT NULL DEFAULT ''"},
		{"api_tokens", "scopes", "TEXT NOT NULL DEFAULT 'full'"},
		{"api_tokens", "allowed_room_ids", "TEXT NOT NULL DEFAULT ''"},
		{"api_tokens", "is_bot", "INTEGER NOT NULL DEFAULT 1"},
		{"chat_messages", "is_bot", "INTEGER NOT NULL DEFAULT 0"},
		{"chat_messages", "actor_token", "TEXT NOT NULL DEFAULT ''"},
		{"clips", "created_by", "TEXT NOT NULL DEFAULT ''"},
		{"notes", "created_by", "TEXT NOT NULL DEFAULT ''"},
		{"tasks", "created_by", "TEXT NOT NULL DEFAULT ''"},
		{"tasks", "due_time", "TEXT NOT NULL DEFAULT ''"},
		{"task_shares", "allow_edit", "INTEGER NOT NULL DEFAULT 0"},
		{"task_shares", "last_edited_by", "TEXT NOT NULL DEFAULT ''"},
		{"task_shares", "last_edited_at", "TEXT NOT NULL DEFAULT ''"},
		{"money_tx", "created_by", "TEXT NOT NULL DEFAULT ''"},
		{"files", "folder", "TEXT NOT NULL DEFAULT ''"},
	}
	for _, a := range alters {
		if err := s.ensureColumn(a[0], a[1], a[2]); err != nil {
			return fmt.Errorf("alter %s.%s: %w", a[0], a[1], err)
		}
	}

	// Default settings (only if absent)
	_, _ = s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_chat_msg_peer_uuid ON chat_messages(peer_uuid) WHERE peer_uuid != ''`)
	defaults := map[string]string{
		"currency":       "IDR",
		"owner":          "Me",
		"monthly_budget": "0",
	}
	for k, v := range defaults {
		if _, err := s.db.Exec(
			`INSERT OR IGNORE INTO settings (key, value, updated_at) VALUES (?, ?, ?)`,
			k, v, nowISO(),
		); err != nil {
			return err
		}
	}

	// Seed a few starter habits only when both habits & habit_logs are completely empty
	var hCount int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM habits`).Scan(&hCount); err == nil && hCount == 0 {
		starters := []struct {
			name  string
			icon  string
			color string
		}{
			{"Hydrate", "💧", "#58a6ff"},
			{"Move / Exercise", "🏃", "#3fb950"},
			{"Read / Learn", "📖", "#a371f7"},
			{"Journal", "✍", "#d29922"},
		}
		for i, st := range starters {
			_, _ = s.db.Exec(
				`INSERT INTO habits (name, icon, color, sort_order, created_at) VALUES (?, ?, ?, ?, ?)`,
				st.name, st.icon, st.color, i, nowISO(),
			)
		}
	}

	return nil
}

func nowISO() string {
	return time.Now().Format(time.RFC3339)
}

func todayStr() string {
	return time.Now().Format("2006-01-02")
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Settings

func (s *Store) getSetting(key string) (string, bool) {
	var val string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&val)
	if err != nil {
		return "", false
	}
	return val, true
}

func (s *Store) setSetting(key, val string) error {
	_, err := s.db.Exec(
		`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
		key, val, nowISO(),
	)
	return err
}

func (s *Store) publicSettings() map[string]string {
	out := map[string]string{
		"currency":        "IDR",
		"owner":           "Me",
		"monthly_budget":  "0",
		"chat_bg_file_id": "",
		"chat_bg_dim":     "0.65",
		"chat_bg_public":  "1",
	}
	rows, err := s.db.Query(`SELECT key, value FROM settings WHERE key NOT LIKE '%hash%' AND key NOT LIKE '%secret%'`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err == nil {
			out[k] = v
		}
	}
	return out
}

// Sessions

func (s *Store) createSession(ttl time.Duration) (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	token := hex.EncodeToString(buf)
	now := time.Now()
	_, err := s.db.Exec(
		`INSERT INTO sessions (token, created_at, expires_at) VALUES (?, ?, ?)`,
		token, now.Format(time.RFC3339), now.Add(ttl).Format(time.RFC3339),
	)
	return token, err
}

func (s *Store) validSession(token string) bool {
	if token == "" {
		return false
	}
	var expiresAt string
	err := s.db.QueryRow(`SELECT expires_at FROM sessions WHERE token = ?`, token).Scan(&expiresAt)
	if err != nil {
		return false
	}
	exp, err := time.Parse(time.RFC3339, expiresAt)
	if err != nil {
		return false
	}
	if time.Now().After(exp) {
		_, _ = s.db.Exec(`DELETE FROM sessions WHERE token = ?`, token)
		return false
	}
	return true
}

func (s *Store) deleteSession(token string) {
	_, _ = s.db.Exec(`DELETE FROM sessions WHERE token = ?`, token)
}

func (s *Store) clearOtherSessions(keepToken string) {
	_, _ = s.db.Exec(`DELETE FROM sessions WHERE token != ?`, keepToken)
}

func (s *Store) cleanupExpiredSessions() {
	rows, err := s.db.Query(`SELECT token, expires_at FROM sessions`)
	if err != nil {
		return
	}
	defer rows.Close()
	now := time.Now()
	var dead []string
	for rows.Next() {
		var tok, expStr string
		if err := rows.Scan(&tok, &expStr); err == nil {
			if exp, err := time.Parse(time.RFC3339, expStr); err != nil || now.After(exp) {
				dead = append(dead, tok)
			}
		}
	}
	for _, tok := range dead {
		_, _ = s.db.Exec(`DELETE FROM sessions WHERE token = ?`, tok)
	}
}

// Backups (VACUUM INTO creates an atomic, defragmented, WAL-folded SQLite snapshot)

type BackupInfo struct {
	Name      string `json:"name"`
	SizeBytes int64  `json:"size_bytes"`
	CreatedAt string `json:"created_at"`
}

func (s *Store) createBackup(keep int) (BackupInfo, error) {
	if keep <= 0 {
		keep = 14
	}
	if err := os.MkdirAll(s.backupsDir, 0o750); err != nil {
		return BackupInfo{}, err
	}
	now := time.Now()
	name := fmt.Sprintf("portal-%s-%03d.db", now.Format("20060102-150405"), now.Nanosecond()/1e6)
	dst := filepath.Join(s.backupsDir, name)
	for seq := 1; ; seq++ {
		if _, err := os.Stat(dst); os.IsNotExist(err) {
			break
		}
		name = fmt.Sprintf("portal-%s-%03d-%02d.db", now.Format("20060102-150405"), now.Nanosecond()/1e6, seq)
		dst = filepath.Join(s.backupsDir, name)
	}
	escaped := strings.ReplaceAll(dst, "'", "''")
	if _, err := s.db.Exec(fmt.Sprintf(`VACUUM INTO '%s';`, escaped)); err != nil {
		return BackupInfo{}, err
	}
	st, err := os.Stat(dst)
	if err != nil {
		return BackupInfo{}, err
	}

	// Rotate older backups (newest first by ModTime, then Name)
	entries, err := os.ReadDir(s.backupsDir)
	if err == nil {
		type bf struct {
			name string
			mod  int64
		}
		var files []bf
		for _, e := range entries {
			if !e.IsDir() && strings.HasPrefix(e.Name(), "portal-") && strings.HasSuffix(e.Name(), ".db") {
				if info, err := e.Info(); err == nil {
					files = append(files, bf{name: e.Name(), mod: info.ModTime().UnixNano()})
				}
			}
		}
		sort.Slice(files, func(i, j int) bool {
			if files[i].mod != files[j].mod {
				return files[i].mod > files[j].mod
			}
			return files[i].name > files[j].name
		})
		for i := keep; i < len(files); i++ {
			_ = os.Remove(filepath.Join(s.backupsDir, files[i].name))
		}
	}

	return BackupInfo{
		Name:      name,
		SizeBytes: st.Size(),
		CreatedAt: st.ModTime().Format(time.RFC3339),
	}, nil
}

func (s *Store) listBackups() ([]BackupInfo, error) {
	entries, err := os.ReadDir(s.backupsDir)
	if err != nil {
		return []BackupInfo{}, nil
	}
	out := []BackupInfo{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".db") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, BackupInfo{
			Name:      e.Name(),
			SizeBytes: info.Size(),
			CreatedAt: info.ModTime().Format(time.RFC3339),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out, nil
}

func (s *Store) safeBackupPath(name string) (string, bool) {
	if name == "" || strings.Contains(name, "/") || strings.Contains(name, "\\") || strings.Contains(name, "..") || !strings.HasSuffix(name, ".db") {
		return "", false
	}
	p := filepath.Join(s.backupsDir, name)
	if _, err := os.Stat(p); err != nil {
		return "", false
	}
	return p, true
}

type DiskUsage struct {
	Path       string `json:"path"`
	TotalBytes uint64 `json:"total_bytes"`
	UsedBytes  uint64 `json:"used_bytes"`
	FreeBytes  uint64 `json:"free_bytes"`
}

func diskUsage(path string) DiskUsage {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return DiskUsage{Path: path}
	}
	bsize := uint64(st.Bsize)
	total := st.Blocks * bsize
	free := st.Bavail * bsize
	used := uint64(0)
	if total >= free {
		used = total - free
	}
	return DiskUsage{
		Path:       path,
		TotalBytes: total,
		UsedBytes:  used,
		FreeBytes:  free,
	}
}

func dirSizeBytes(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}
