package backup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mantikafasi/ayar/internal/config"
	"github.com/mantikafasi/ayar/internal/schema"
	"github.com/mantikafasi/ayar/internal/store"
)

const testSchema = `{"sections":[{"id":"general","fields":[
  {"key":"prefix","type":"string","default":"!"},
  {"key":"token","type":"secret"}
]}]}`

func openStore(t *testing.T, dir string) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(dir, DBFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// seed makes app "bot" with the test schema and a stored token value.
func seed(t *testing.T, st *store.Store, secret bool) {
	t.Helper()
	sc, err := schema.Parse([]byte(testSchema))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateApp("bot", "Bot", "hash-bot"); err != nil {
		t.Fatal(err)
	}
	edits := []store.Edit{{Key: "token", Value: json.RawMessage(`"s3cret"`), Secret: secret}}
	if _, _, err := st.Apply(context.Background(), "bot", "test", edits, sc.Hash(), sc.Canonical()); err != nil {
		t.Fatal(err)
	}
}

func token(t *testing.T, st *store.Store) string {
	t.Helper()
	vals, _, err := st.Values("bot")
	if err != nil {
		t.Fatal(err)
	}
	return string(vals["token"])
}

func TestKeyCreatedAndReused(t *testing.T) {
	dir := t.TempDir()
	c := config.Default()
	c.DataDir = dir
	st := openStore(t, dir)
	info, err := SetupKey(c, st)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Created || info.Source != filepath.Join(dir, KeyFile) {
		t.Fatalf("info = %+v", info)
	}
	fi, err := os.Stat(filepath.Join(dir, KeyFile))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode %v", fi.Mode().Perm())
	}
	seed(t, st, true)
	if n, _ := st.EncryptedCount(); n == 0 {
		t.Fatal("secret not encrypted")
	}
	st.Close()

	// Second start: the same file is used and opens the stored secret.
	st2 := openStore(t, dir)
	info, err = SetupKey(c, st2)
	if err != nil {
		t.Fatal(err)
	}
	if info.Created {
		t.Fatal("key created again")
	}
	if got := token(t, st2); got != `"s3cret"` {
		t.Fatalf("token = %s", got)
	}
}

func TestKeyFromConfigAndFile(t *testing.T) {
	dir := t.TempDir()
	key := store.NewKey()
	c := config.Default()
	c.DataDir = dir
	c.SecretKey = key
	st := openStore(t, dir)
	if _, err := SetupKey(c, st); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, KeyFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("default key file written although a key was configured")
	}
	seed(t, st, true)
	st.Close()

	// The same key from a file opens the secret.
	kf := filepath.Join(t.TempDir(), "k")
	os.WriteFile(kf, []byte(key+"\n"), 0o600)
	c.SecretKey, c.SecretKeyFile = "", kf
	st2 := openStore(t, dir)
	if _, err := SetupKey(c, st2); err != nil {
		t.Fatal(err)
	}
	if got := token(t, st2); got != `"s3cret"` {
		t.Fatalf("token = %s", got)
	}
}

func TestBadKey(t *testing.T) {
	dir := t.TempDir()
	c := config.Default()
	c.DataDir = dir
	c.SecretKey = "not a key"
	if _, err := SetupKey(c, openStore(t, dir)); err == nil || !strings.Contains(err.Error(), "AYAR_SECRET_KEY") {
		t.Fatalf("err = %v", err)
	}
	c.SecretKey = ""
	c.SecretKeyFile = filepath.Join(dir, "missing.key")
	if _, err := SetupKey(c, openStore(t, dir)); err == nil {
		t.Fatal("missing key file accepted")
	}
	bad := filepath.Join(dir, "bad.key")
	os.WriteFile(bad, []byte("short"), 0o600)
	c.SecretKeyFile = bad
	if _, err := SetupKey(c, openStore(t, dir)); err == nil {
		t.Fatal("bad key file accepted")
	}
}

func TestEncryptedRowsNeedTheirKey(t *testing.T) {
	dir := t.TempDir()
	c := config.Default()
	c.DataDir = dir
	st := openStore(t, dir)
	if _, err := SetupKey(c, st); err != nil {
		t.Fatal(err)
	}
	seed(t, st, true)
	st.Close()

	// Key file lost: refuse, and don't make a new one.
	os.Remove(filepath.Join(dir, KeyFile))
	_, err := SetupKey(c, openStore(t, dir))
	if err == nil || !strings.Contains(err.Error(), "no secret key") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, KeyFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a new key file was created")
	}

	// A different key: refuse.
	c.SecretKey = store.NewKey()
	_, err = SetupKey(c, openStore(t, dir))
	if err == nil || !strings.Contains(err.Error(), "does not open") {
		t.Fatalf("err = %v", err)
	}
}

func TestEncryptSecrets(t *testing.T) {
	dir := t.TempDir()
	st := openStore(t, dir)
	seed(t, st, true) // no box yet: stored plain
	if n, _ := st.EncryptedCount(); n != 0 {
		t.Fatalf("encrypted before a key: %d", n)
	}
	c := config.Default()
	c.DataDir = dir
	if _, err := SetupKey(c, st); err != nil {
		t.Fatal(err)
	}
	n, err := EncryptSecrets(st)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("encrypted %d values, want 1", n)
	}
	if n, _ := st.EncryptedCount(); n < 2 { // the value and its history row
		t.Fatalf("encrypted rows = %d", n)
	}
	if got := token(t, st); got != `"s3cret"` {
		t.Fatalf("token = %s", got)
	}
	// Raw file no longer holds the plain secret.
	path, _ := st.Path()
	b := mustBackup(t, st)
	raw, _ := os.ReadFile(b)
	if strings.Contains(string(raw), "s3cret") {
		t.Fatalf("plain secret in %s (db %s)", b, path)
	}
}

func mustBackup(t *testing.T, st *store.Store) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "b.db")
	if err := Write(st, p, false); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestWriteAndRestore(t *testing.T) {
	dir := t.TempDir()
	st := openStore(t, dir)
	seed(t, st, false)
	out := filepath.Join(t.TempDir(), "copy.db")
	if err := Write(st, out, false); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(out); fi.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode %v", fi.Mode().Perm())
	}
	if err := Write(st, out, false); err == nil || !strings.Contains(err.Error(), "-force") {
		t.Fatalf("overwrite without force: %v", err)
	}
	if err := Write(st, out, true); err != nil {
		t.Fatalf("force: %v", err)
	}
	if err := store.CheckFile(out); err != nil {
		t.Fatal(err)
	}

	// Change the live data, then restore the copy.
	if err := st.DeleteApp("bot"); err != nil {
		t.Fatal(err)
	}
	st.Close()
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	aside, err := Restore(dir, out, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "ayar.db.before-restore-20261214-100000"); aside != want {
		t.Fatalf("aside = %q, want %q", aside, want)
	}
	if _, err := os.Stat(aside); err != nil {
		t.Fatal(err)
	}
	st2 := openStore(t, dir)
	if got := token(t, st2); got != `"s3cret"` {
		t.Fatalf("restored token = %s", got)
	}
	st2.Close()
	// The old database still opens and has no app.
	old, err := store.Open(aside)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if _, err := old.GetApp("bot"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old db app: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ayar.db.restoring")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("temp file left behind")
	}
}

func TestRestoreRejects(t *testing.T) {
	dir := t.TempDir()
	st := openStore(t, dir)
	seed(t, st, false)
	st.Close()
	before, _ := os.ReadFile(filepath.Join(dir, DBFile))

	other := t.TempDir()
	junk := filepath.Join(other, "junk.db")
	os.WriteFile(junk, []byte("hello, not a database at all, really not"), 0o600)

	foreign := filepath.Join(other, "foreign.db")
	db, err := sql.Open("sqlite", "file:"+foreign)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE x(a); PRAGMA user_version=1`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	future := filepath.Join(other, "future.db")
	fst, err := store.Open(future)
	if err != nil {
		t.Fatal(err)
	}
	fst.Close()
	db, _ = sql.Open("sqlite", "file:"+future)
	if _, err := db.Exec(`PRAGMA user_version=999`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	for name, p := range map[string]string{"junk": junk, "foreign": foreign, "future": future, "missing": filepath.Join(other, "nope.db")} {
		if _, err := Restore(dir, p, time.Now()); err == nil {
			t.Errorf("%s: restored", name)
		}
	}
	if _, err := Restore(dir, filepath.Join(dir, DBFile), time.Now()); err == nil {
		t.Error("restored the live file onto itself")
	}
	after, _ := os.ReadFile(filepath.Join(dir, DBFile))
	if string(before) != string(after) {
		t.Fatal("live database changed by a refused restore")
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.Contains(e.Name(), "before-restore") || strings.Contains(e.Name(), "restoring") {
			t.Fatalf("left %s", e.Name())
		}
	}
}

func TestRotateAndScheduled(t *testing.T) {
	dir := filepath.Join(t.TempDir(), Dir)
	os.MkdirAll(dir, 0o700)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		os.WriteFile(filepath.Join(dir, ScheduledName(base.Add(time.Duration(i)*time.Hour))), nil, 0o600)
	}
	os.WriteFile(filepath.Join(dir, "keep-me.db"), nil, 0o600)
	removed, err := Rotate(dir, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 2 || !strings.HasSuffix(removed[0], "ayar-20260101-000000.db") || !strings.HasSuffix(removed[1], "ayar-20260101-010000.db") {
		t.Fatalf("removed %v", removed)
	}
	if _, err := os.Stat(filepath.Join(dir, "keep-me.db")); err != nil {
		t.Fatal("rotation touched another file")
	}
	if got := Latest(dir); !got.Equal(base.Add(4 * time.Hour)) {
		t.Fatalf("latest = %v", got)
	}

	st := openStore(t, t.TempDir())
	seed(t, st, false)
	p, err := Scheduled(st, dir, 3, base.Add(10*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(p) != "ayar-20260101-100000.db" {
		t.Fatalf("path %s", p)
	}
	if err := store.CheckFile(p); err != nil {
		t.Fatal(err)
	}
	names, _ := scheduled(dir)
	if len(names) != 3 || names[2] != "ayar-20260101-100000.db" || names[0] != "ayar-20260101-030000.db" {
		t.Fatalf("after scheduled: %v", names)
	}
}

func TestRunWritesBackup(t *testing.T) {
	st := openStore(t, t.TempDir())
	seed(t, st, false)
	dir := filepath.Join(t.TempDir(), Dir)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		Run(ctx, st, dir, time.Hour, 2, discard())
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if names, _ := scheduled(dir); len(names) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no backup written")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-done
}

func TestLock(t *testing.T) {
	dir := t.TempDir()
	a, err := TryLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := TryLock(dir); !errors.Is(err, ErrLocked) {
		t.Fatalf("second lock: %v", err)
	}
	a.Release()
	b, err := TryLock(dir)
	if err != nil {
		t.Fatalf("after release: %v", err)
	}
	b.Release()
}

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
