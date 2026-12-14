package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
)

// SchemaVersion is the database version (PRAGMA user_version) this build
// migrates to.
func SchemaVersion() int { return len(migrations) }

// Path returns the file the main database lives in.
func (s *Store) Path() (string, error) {
	rows, err := s.db.Query(`PRAGMA database_list`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var seq int
		var name, file string
		if err := rows.Scan(&seq, &name, &file); err != nil {
			return "", err
		}
		if name == "main" {
			return file, rows.Err()
		}
	}
	return "", errors.New("main database not found")
}

// BackupTo writes a consistent copy of the database to path with VACUUM INTO.
// It works while the server is serving (WAL mode lets writers go on). path
// must not exist or be an empty file. The copy is made readable by the owner
// only, since it holds password hashes and (encrypted) secrets.
func (s *Store) BackupTo(path string) error {
	if _, err := s.db.Exec(`VACUUM INTO ?`, path); err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	return os.Chmod(path, 0o600)
}

// EncryptedCount returns how many stored rows are encrypted with the secret key.
func (s *Store) EncryptedCount() (int64, error) {
	var total int64
	for _, t := range []string{"settings", "changes", "notify_channels"} {
		var n int64
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM ` + t + ` WHERE enc<>0`).Scan(&n); err != nil {
			return 0, err
		}
		total += n
	}
	return total, nil
}

// CheckKey makes sure the current box opens stored encrypted settings, so a
// server started with the wrong key fails at once rather than on first read.
func (s *Store) CheckKey() error {
	var app, scope, key, value string
	err := s.db.QueryRow(`SELECT app, scope, key, value FROM settings WHERE enc<>0 LIMIT 1`).Scan(&app, &scope, &key, &value)
	if errors.Is(err, sql.ErrNoRows) {
		err = s.db.QueryRow(`SELECT app, scope, key, new_value FROM changes WHERE enc<>0 LIMIT 1`).Scan(&app, &scope, &key, &value)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = s.open(settingCtx(app, scope, key), value, 1)
	return err
}

// CheckFile opens a database file that is not in use and makes sure it is an
// ayar database this build can use: it passes PRAGMA integrity_check, its
// version is one this build knows, and it has the apps and users tables.
func CheckFile(path string) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	hdr := make([]byte, 16)
	_, err = f.ReadAt(hdr, 0)
	f.Close()
	if err != nil || string(hdr) != "SQLite format 3\x00" {
		return errors.New("not an SQLite database")
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	rows, err := db.Query(`PRAGMA integrity_check`)
	if err != nil {
		return err
	}
	var problems []string
	for rows.Next() {
		var msg string
		if err := rows.Scan(&msg); err != nil {
			rows.Close()
			return err
		}
		if msg != "ok" {
			problems = append(problems, msg)
		}
	}
	rows.Close()
	if len(problems) > 0 {
		if len(problems) > 5 {
			problems = problems[:5]
		}
		return fmt.Errorf("failed the integrity check: %s", strings.Join(problems, "; "))
	}
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	if v < 1 || v > SchemaVersion() {
		return fmt.Errorf("database version %d; this ayar knows versions 1 to %d", v, SchemaVersion())
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('apps','users','settings')`).Scan(&n); err != nil {
		return err
	}
	if n != 3 {
		return errors.New("not an ayar database")
	}
	return nil
}
