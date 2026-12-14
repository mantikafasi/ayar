package e2e

import (
	"database/sql"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mantikafasi/ayar/internal/store"
)

func TestBackupDownload(t *testing.T) {
	e := setup(t)
	key, _ := store.ParseKey(store.NewKey())
	box, _ := store.NewBox(key)
	e.st.SetBox(box)

	schema := `{"sections":[{"id":"g","fields":[{"key":"name","type":"string"},{"key":"token","type":"secret"}]}]}`
	req, _ := http.NewRequest("PUT", e.ts.URL+"/ui/api/apps/music-bot/schema", strings.NewReader(schema))
	req.Header.Set("X-CSRF-Token", e.csrf)
	resp, err := e.ui.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("schema: %v %v", err, resp)
	}
	resp.Body.Close()
	if code := e.save(map[string]any{"name": "jukebox", "token": "hunter2-very-secret"}); code != 200 {
		t.Fatalf("save: %d", code)
	}

	// Admin downloads a consistent copy.
	req, _ = http.NewRequest("GET", e.ts.URL+"/ui/api/admin/backup", nil)
	resp, err = e.ui.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("backup: %d %s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/octet-stream" {
		t.Fatalf("content type %q", ct)
	}
	cd := resp.Header.Get("Content-Disposition")
	if !regexp.MustCompile(`^attachment; filename="ayar-backup-\d{8}-\d{6}\.db"$`).MatchString(cd) {
		t.Fatalf("content disposition %q", cd)
	}
	if strings.Contains(string(body), "hunter2-very-secret") {
		t.Fatal("backup holds the secret in plain text")
	}
	file := filepath.Join(t.TempDir(), "backup.db")
	if err := os.WriteFile(file, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.CheckFile(file); err != nil {
		t.Fatalf("backup check: %v", err)
	}
	db, err := sql.Open("sqlite", "file:"+file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var name string
	if err := db.QueryRow(`SELECT name FROM apps WHERE slug='music-bot'`).Scan(&name); err != nil || name != "Music bot" {
		t.Fatalf("app in backup: %q %v", name, err)
	}
	var plain string
	if err := db.QueryRow(`SELECT value FROM settings WHERE app='music-bot' AND key='name'`).Scan(&plain); err != nil || plain != `"jukebox"` {
		t.Fatalf("setting in backup: %q %v", plain, err)
	}

	// The backup opens with the same key and shows the secret.
	bst, err := store.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer bst.Close()
	bst.SetBox(box)
	vals, _, err := bst.Values("music-bot")
	if err != nil || string(vals["token"]) != `"hunter2-very-secret"` {
		t.Fatalf("secret from backup: %s %v", vals["token"], err)
	}

	// No temp files left in the data directory.
	ents, _ := os.ReadDir(e.dir)
	for _, en := range ents {
		if strings.HasPrefix(en.Name(), ".ayar-download-") {
			t.Fatalf("temp left: %s", en.Name())
		}
	}

	// A signed-in user who is not an admin gets 403.
	if code := e.call("POST", "/ui/api/users", map[string]any{"username": "ali", "password": "password1", "role": "user",
		"access": map[string]string{"music-bot": "manage"}}, nil); code != 201 {
		t.Fatalf("create user: %d", code)
	}
	ali := e.as("ali", "password1")
	var errBody struct{ Error string }
	if code := ali.call("GET", "/ui/api/admin/backup", nil, &errBody); code != 403 || errBody.Error == "" {
		t.Fatalf("non-admin backup: %d %+v", code, errBody)
	}
	// Signed out: 401.
	anon := &http.Client{}
	resp, err = anon.Get(e.ts.URL + "/ui/api/admin/backup")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("anonymous backup: %d", resp.StatusCode)
	}
}
