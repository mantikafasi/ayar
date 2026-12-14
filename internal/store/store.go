// Package store keeps apps, schemas, settings and the change log in SQLite.
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// ErrNotFound is returned when a row does not exist.
var ErrNotFound = errors.New("not found")

// Store wraps the SQLite database. Writes are serialized with a mutex so
// revisions are assigned strictly in order.
type Store struct {
	db  *sql.DB
	mu  sync.Mutex
	box *Box // encrypts secret values at rest; nil leaves them plain
}

var migrations = []string{
	`CREATE TABLE users (
		id INTEGER PRIMARY KEY,
		username TEXT NOT NULL UNIQUE,
		pass_hash TEXT NOT NULL,
		created_at INTEGER NOT NULL
	);
	CREATE TABLE sessions (
		token_hash TEXT PRIMARY KEY,
		user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		csrf TEXT NOT NULL,
		expires_at INTEGER NOT NULL
	);
	CREATE TABLE apps (
		slug TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		key_hash TEXT UNIQUE,
		schema_hash TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL
	);
	CREATE TABLE schemas (
		app TEXT NOT NULL REFERENCES apps(slug) ON DELETE CASCADE,
		hash TEXT NOT NULL,
		body TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		PRIMARY KEY (app, hash)
	);
	CREATE TABLE settings (
		app TEXT NOT NULL REFERENCES apps(slug) ON DELETE CASCADE,
		scope TEXT NOT NULL DEFAULT '',
		key TEXT NOT NULL,
		value TEXT NOT NULL,
		rev INTEGER NOT NULL,
		actor TEXT NOT NULL,
		updated_at INTEGER NOT NULL,
		PRIMARY KEY (app, scope, key)
	);
	CREATE TABLE changes (
		id INTEGER PRIMARY KEY,
		app TEXT NOT NULL REFERENCES apps(slug) ON DELETE CASCADE,
		rev INTEGER NOT NULL,
		scope TEXT NOT NULL DEFAULT '',
		key TEXT NOT NULL,
		old_value TEXT,
		new_value TEXT NOT NULL,
		actor TEXT NOT NULL,
		note TEXT NOT NULL DEFAULT '',
		at INTEGER NOT NULL
	);
	CREATE INDEX changes_app_rev ON changes(app, rev);
	CREATE TABLE app_rev (
		app TEXT PRIMARY KEY REFERENCES apps(slug) ON DELETE CASCADE,
		rev INTEGER NOT NULL
	);`,
	// 2: roles, per-app access, passkeys, personal API tokens, metrics.
	`ALTER TABLE users ADD COLUMN role TEXT NOT NULL DEFAULT 'admin';
	ALTER TABLE users ADD COLUMN webauthn_id BLOB;
	CREATE TABLE app_access (
		user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		app TEXT NOT NULL REFERENCES apps(slug) ON DELETE CASCADE,
		level TEXT NOT NULL,
		PRIMARY KEY (user_id, app)
	);
	CREATE TABLE passkeys (
		id BLOB PRIMARY KEY,
		user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name TEXT NOT NULL,
		data TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		last_used_at INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE user_tokens (
		id INTEGER PRIMARY KEY,
		user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name TEXT NOT NULL,
		token_hash TEXT NOT NULL UNIQUE,
		created_at INTEGER NOT NULL,
		last_used_at INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE metrics (
		app TEXT NOT NULL REFERENCES apps(slug) ON DELETE CASCADE,
		name TEXT NOT NULL,
		ts INTEGER NOT NULL,
		value REAL NOT NULL
	);
	CREATE INDEX metrics_app_name_ts ON metrics(app, name, ts);`,
	// 3: encrypted secrets, scopes, actions, alerts.
	`ALTER TABLE settings ADD COLUMN enc INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE changes ADD COLUMN enc INTEGER NOT NULL DEFAULT 0;
	CREATE INDEX changes_app_id ON changes(app, id);
	CREATE TABLE scopes (
		app TEXT NOT NULL REFERENCES apps(slug) ON DELETE CASCADE,
		id TEXT NOT NULL,
		name TEXT NOT NULL DEFAULT '',
		added_by TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		seen_at INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (app, id)
	);
	CREATE TABLE action_runs (
		id INTEGER PRIMARY KEY,
		app TEXT NOT NULL REFERENCES apps(slug) ON DELETE CASCADE,
		action TEXT NOT NULL,
		label TEXT NOT NULL,
		scope TEXT NOT NULL DEFAULT '',
		params TEXT NOT NULL DEFAULT '{}',
		actor TEXT NOT NULL,
		status TEXT NOT NULL,
		message TEXT NOT NULL DEFAULT '',
		results TEXT NOT NULL DEFAULT '[]',
		started_at INTEGER NOT NULL,
		finished_at INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX action_runs_app ON action_runs(app, id);
	CREATE TABLE notify_channels (
		id INTEGER PRIMARY KEY,
		name TEXT NOT NULL UNIQUE,
		kind TEXT NOT NULL,
		config BLOB NOT NULL,
		enc INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL
	);
	CREATE TABLE alert_rules (
		id INTEGER PRIMARY KEY,
		app TEXT NOT NULL REFERENCES apps(slug) ON DELETE CASCADE,
		name TEXT NOT NULL,
		kind TEXT NOT NULL,
		metric TEXT NOT NULL DEFAULT '',
		agg TEXT NOT NULL DEFAULT 'avg',
		op TEXT NOT NULL DEFAULT '>',
		threshold REAL NOT NULL DEFAULT 0,
		for_secs INTEGER NOT NULL DEFAULT 300,
		channels TEXT NOT NULL DEFAULT '[]',
		enabled INTEGER NOT NULL DEFAULT 1,
		state TEXT NOT NULL DEFAULT 'ok',
		state_since INTEGER NOT NULL DEFAULT 0,
		last_value REAL,
		last_eval INTEGER NOT NULL DEFAULT 0,
		created_by TEXT NOT NULL,
		created_at INTEGER NOT NULL
	);
	CREATE TABLE alert_events (
		id INTEGER PRIMARY KEY,
		rule_id INTEGER NOT NULL REFERENCES alert_rules(id) ON DELETE CASCADE,
		app TEXT NOT NULL REFERENCES apps(slug) ON DELETE CASCADE,
		state TEXT NOT NULL,
		value REAL,
		message TEXT NOT NULL,
		sent TEXT NOT NULL DEFAULT '',
		at INTEGER NOT NULL
	);
	CREATE INDEX alert_events_app ON alert_events(app, id);`,
}

// Open opens (and migrates) the database at path.
func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	for i := v; i < len(migrations); i++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func now() int64 { return time.Now().Unix() }

// CreateSession stores a session by the hash of its token.
func (s *Store) CreateSession(tokenHash string, userID int64, csrf string, expires time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO sessions(token_hash, user_id, csrf, expires_at) VALUES(?,?,?,?)`, tokenHash, userID, csrf, expires.Unix())
	return err
}

// Session returns the user and CSRF token for a session token hash.
func (s *Store) Session(tokenHash string) (*User, string, error) {
	var csrf string
	u, err := scanUser(s.db.QueryRow(`SELECT `+userCols+`, s.csrf FROM sessions s JOIN users u ON u.id=s.user_id
		WHERE s.token_hash=? AND s.expires_at>?`, tokenHash, now()), &csrf)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	return u, csrf, err
}

// DeleteSession signs a session out.
func (s *Store) DeleteSession(tokenHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash=?`, tokenHash)
	return err
}

// App is a registered app.
type App struct {
	Slug       string `json:"slug"`
	Name       string `json:"name"`
	SchemaHash string `json:"schema_hash"`
	Rev        int64  `json:"rev"`
	CreatedAt  int64  `json:"created_at"`
	HasKey     bool   `json:"has_key"`
}

const appCols = `a.slug, a.name, a.schema_hash, COALESCE(r.rev,0), a.created_at, a.key_hash IS NOT NULL`

func scanApp(sc interface{ Scan(...any) error }) (*App, error) {
	a := &App{}
	err := sc.Scan(&a.Slug, &a.Name, &a.SchemaHash, &a.Rev, &a.CreatedAt, &a.HasKey)
	return a, err
}

// CreateApp registers an app with the hash of its API key.
func (s *Store) CreateApp(slug, name, keyHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO apps(slug, name, key_hash, created_at) VALUES(?,?,?,?)`, slug, name, keyHash, now()); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO app_rev(app, rev) VALUES(?,0)`, slug); err != nil {
		return err
	}
	return tx.Commit()
}

// ListApps returns every app.
func (s *Store) ListApps() ([]*App, error) {
	rows, err := s.db.Query(`SELECT ` + appCols + ` FROM apps a LEFT JOIN app_rev r ON r.app=a.slug ORDER BY a.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*App
	for rows.Next() {
		a, err := scanApp(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetApp returns one app.
func (s *Store) GetApp(slug string) (*App, error) {
	a, err := scanApp(s.db.QueryRow(`SELECT `+appCols+` FROM apps a LEFT JOIN app_rev r ON r.app=a.slug WHERE a.slug=?`, slug))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return a, err
}

// AppByKeyHash finds the app an API key belongs to.
func (s *Store) AppByKeyHash(keyHash string) (*App, error) {
	a, err := scanApp(s.db.QueryRow(`SELECT `+appCols+` FROM apps a LEFT JOIN app_rev r ON r.app=a.slug WHERE a.key_hash=?`, keyHash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return a, err
}

// SetAppKey replaces an app's key hash.
func (s *Store) SetAppKey(slug, keyHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE apps SET key_hash=? WHERE slug=?`, keyHash, slug)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteApp removes an app and all its data.
func (s *Store) DeleteApp(slug string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM apps WHERE slug=?`, slug)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Schema returns the stored body of an app's current schema, or nil.
func (s *Store) Schema(slug string) ([]byte, error) {
	var body string
	err := s.db.QueryRow(`SELECT sc.body FROM apps a JOIN schemas sc ON sc.app=a.slug AND sc.hash=a.schema_hash WHERE a.slug=?`, slug).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return []byte(body), err
}

// Prune deletes change log rows and expired sessions older than the cutoff.
func (s *Store) Prune(before time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM changes WHERE at<?`, before.Unix())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	_, err = s.db.Exec(`DELETE FROM sessions WHERE expires_at<?`, now())
	return n, err
}
