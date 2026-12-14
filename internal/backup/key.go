// Package backup holds the secret key setup, database backups (on demand and
// scheduled), rotation of old backups and offline restore.
package backup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/mantikafasi/ayar/internal/config"
	"github.com/mantikafasi/ayar/internal/schema"
	"github.com/mantikafasi/ayar/internal/store"
)

// KeyFile is the default key file name inside the data directory.
const KeyFile = "secret.key"

// KeyInfo says where the secret key came from.
type KeyInfo struct {
	Source  string // "AYAR_SECRET_KEY/secret_key", or the key file path
	Created bool   // a new key file was written on this start
}

// SetupKey loads the secret key and turns on encryption in st.
//
// Order: secret_key (AYAR_SECRET_KEY), then secret_key_file
// (AYAR_SECRET_KEY_FILE, which must exist), then <data_dir>/secret.key, which
// is created (mode 0600) when missing. A new key is only created when the
// database has no encrypted rows; otherwise the start is refused, since a new
// key could not open them. A key that does not open stored secrets is refused
// too.
func SetupKey(c config.Config, st *store.Store) (KeyInfo, error) {
	var key []byte
	var info KeyInfo
	var err error
	switch {
	case c.SecretKey != "":
		info.Source = "secret_key"
		if key, err = store.ParseKey(c.SecretKey); err != nil {
			return info, fmt.Errorf("secret_key / AYAR_SECRET_KEY: %w", err)
		}
	case c.SecretKeyFile != "":
		info.Source = c.SecretKeyFile
		data, err := os.ReadFile(c.SecretKeyFile)
		if err != nil {
			return info, fmt.Errorf("secret_key_file / AYAR_SECRET_KEY_FILE: %w", err)
		}
		if key, err = store.ParseKey(string(data)); err != nil {
			return info, fmt.Errorf("%s: %w", c.SecretKeyFile, err)
		}
	default:
		path := filepath.Join(c.DataDir, KeyFile)
		info.Source = path
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			n, err := st.EncryptedCount()
			if err != nil {
				return info, err
			}
			if n > 0 {
				return info, fmt.Errorf("the database holds %d encrypted value(s) but there is no secret key: "+
					"put the original key back at %s, or set AYAR_SECRET_KEY / AYAR_SECRET_KEY_FILE to it", n, path)
			}
		}
		key, info.Created, err = store.LoadOrCreateKey(path)
		if err != nil {
			return info, fmt.Errorf("%s: %w", path, err)
		}
	}
	box, err := store.NewBox(key)
	if err != nil {
		return info, err
	}
	st.SetBox(box)
	if err := st.CheckKey(); err != nil {
		return info, fmt.Errorf("the secret key from %s does not open the stored secrets (%v); use the key they were saved with", info.Source, err)
	}
	return info, nil
}

// EncryptSecrets encrypts any secret-typed values that are still stored in
// plain text (written before a key was set), for every app, using the keys
// of each app's current schema. It returns how many values were encrypted.
func EncryptSecrets(st *store.Store) (int, error) {
	if !st.Encrypting() {
		return 0, nil
	}
	apps, err := st.ListApps()
	if err != nil {
		return 0, err
	}
	total := 0
	for _, a := range apps {
		body, err := st.Schema(a.Slug)
		if err != nil {
			return total, err
		}
		if body == nil {
			continue
		}
		sc, err := schema.Parse(body)
		if err != nil {
			return total, fmt.Errorf("app %s: stored schema: %w", a.Slug, err)
		}
		var keys []string
		for _, k := range sc.Keys() {
			if f, ok := sc.Field(k); ok && f.Type == schema.TypeSecret {
				keys = append(keys, k)
			}
		}
		n, err := st.EncryptStored(a.Slug, keys)
		if err != nil {
			return total, fmt.Errorf("app %s: %w", a.Slug, err)
		}
		total += n
	}
	return total, nil
}
