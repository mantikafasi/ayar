package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
)

// Change is one row of the change log. Scope is set for a per-scope
// override; a null New means the override was removed.
type Change struct {
	ID    int64           `json:"id"`
	Rev   int64           `json:"rev"`
	Scope string          `json:"scope,omitempty"`
	Key   string          `json:"key"`
	Old   json.RawMessage `json:"old"`
	New   json.RawMessage `json:"new"`
	Actor string          `json:"actor"`
	Note  string          `json:"note,omitempty"`
	At    int64           `json:"at"`
	enc   bool
}

// Values returns every stored global value (orphans included) and the current revision.
func (s *Store) Values(slug string) (map[string]json.RawMessage, int64, error) {
	return s.values(s.db, slug)
}

// Overrides returns every stored override, by scope then key.
func (s *Store) Overrides(slug string) (map[string]map[string]json.RawMessage, error) {
	return s.overrides(s.db, slug)
}

type querier interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

func (s *Store) values(q querier, slug string) (map[string]json.RawMessage, int64, error) {
	var rev int64
	if err := q.QueryRow(`SELECT rev FROM app_rev WHERE app=?`, slug).Scan(&rev); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, 0, ErrNotFound
		}
		return nil, 0, err
	}
	rows, err := q.Query(`SELECT key, value, enc FROM settings WHERE app=? AND scope=''`, slug)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := map[string]json.RawMessage{}
	for rows.Next() {
		var k, v string
		var enc int
		if err := rows.Scan(&k, &v, &enc); err != nil {
			return nil, 0, err
		}
		b, err := s.open(settingCtx(slug, "", k), v, enc)
		if err != nil {
			return nil, 0, err
		}
		out[k] = b
	}
	return out, rev, rows.Err()
}

func (s *Store) overrides(q querier, slug string) (map[string]map[string]json.RawMessage, error) {
	rows, err := q.Query(`SELECT scope, key, value, enc FROM settings WHERE app=? AND scope<>''`, slug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]json.RawMessage{}
	for rows.Next() {
		var sc, k, v string
		var enc int
		if err := rows.Scan(&sc, &k, &v, &enc); err != nil {
			return nil, err
		}
		b, err := s.open(settingCtx(slug, sc, k), v, enc)
		if err != nil {
			return nil, err
		}
		if out[sc] == nil {
			out[sc] = map[string]json.RawMessage{}
		}
		out[sc][k] = b
	}
	return out, rows.Err()
}

// Edit is one value to write, with an optional history note. Scope makes it
// an override; Delete removes an override. Secret encrypts it at rest.
type Edit struct {
	Scope  string
	Key    string
	Value  json.RawMessage
	Note   string
	Delete bool
	Secret bool
}

// Apply writes values in one transaction. Unchanged values are skipped. If
// anything changed, the app's revision goes up by one and the changes are
// logged. It returns the new revision and the changes made.
//
// If schemaHash and schemaBody are set, the schema is stored and made current
// in the same transaction.
func (s *Store) Apply(ctx context.Context, slug, actor string, edits []Edit, schemaHash string, schemaBody []byte) (int64, []Change, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback()

	if schemaHash != "" {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO schemas(app, hash, body, created_at) VALUES(?,?,?,?)`, slug, schemaHash, string(schemaBody), now()); err != nil {
			return 0, nil, err
		}
		if _, err := tx.Exec(`UPDATE apps SET schema_hash=? WHERE slug=?`, schemaHash, slug); err != nil {
			return 0, nil, err
		}
	}
	cur, rev, err := s.values(tx, slug)
	if err != nil {
		return 0, nil, err
	}
	var ovr map[string]map[string]json.RawMessage
	for _, e := range edits {
		if e.Scope != "" {
			if ovr, err = s.overrides(tx, slug); err != nil {
				return 0, nil, err
			}
			break
		}
	}
	// Stable order so the change log reads the same every time.
	sort.SliceStable(edits, func(i, j int) bool {
		if edits[i].Scope != edits[j].Scope {
			return edits[i].Scope < edits[j].Scope
		}
		return edits[i].Key < edits[j].Key
	})
	var changes []Change
	t := now()
	for _, e := range edits {
		var old json.RawMessage
		var had bool
		if e.Scope == "" {
			old, had = cur[e.Key]
		} else {
			old, had = ovr[e.Scope][e.Key]
		}
		if e.Delete {
			if !had {
				continue
			}
			e.Value = json.RawMessage("null")
		} else if had && bytes.Equal(old, e.Value) {
			continue
		}
		c := Change{Scope: e.Scope, Key: e.Key, New: e.Value, Actor: actor, Note: e.Note, At: t, enc: e.Secret}
		if had {
			c.Old = old
		}
		changes = append(changes, c)
	}
	if len(changes) == 0 {
		return rev, nil, tx.Commit()
	}
	rev++
	if _, err := tx.Exec(`UPDATE app_rev SET rev=? WHERE app=?`, rev, slug); err != nil {
		return 0, nil, err
	}
	for i := range changes {
		c := &changes[i]
		c.Rev = rev
		sctx := settingCtx(slug, c.Scope, c.Key)
		removed := c.Scope != "" && string(c.New) == "null"
		if removed {
			if _, err := tx.Exec(`DELETE FROM settings WHERE app=? AND scope=? AND key=?`, slug, c.Scope, c.Key); err != nil {
				return 0, nil, err
			}
		} else {
			val, enc := string(c.New), 0
			if c.enc {
				val, enc = s.seal(sctx, c.New)
			}
			if _, err := tx.Exec(`INSERT INTO settings(app, scope, key, value, enc, rev, actor, updated_at) VALUES(?,?,?,?,?,?,?,?)
			ON CONFLICT(app, scope, key) DO UPDATE SET value=excluded.value, enc=excluded.enc, rev=excluded.rev, actor=excluded.actor, updated_at=excluded.updated_at`,
				slug, c.Scope, c.Key, val, enc, rev, actor, t); err != nil {
				return 0, nil, err
			}
		}
		var old any
		nv, enc := string(c.New), 0
		if c.enc && s.box != nil {
			nv, enc = s.seal(sctx, c.New)
			if c.Old != nil {
				old, _ = s.seal(sctx, c.Old)
			}
		} else if c.Old != nil {
			old = string(c.Old)
		}
		res, err := tx.Exec(`INSERT INTO changes(app, rev, scope, key, old_value, new_value, enc, actor, note, at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			slug, rev, c.Scope, c.Key, old, nv, enc, actor, c.Note, t)
		if err != nil {
			return 0, nil, err
		}
		c.ID, _ = res.LastInsertId()
	}
	if err := tx.Commit(); err != nil {
		return 0, nil, err
	}
	return rev, changes, nil
}

func (s *Store) scanChanges(slug string, rows *sql.Rows) ([]Change, error) {
	defer rows.Close()
	var out []Change
	for rows.Next() {
		var c Change
		var old sql.NullString
		var nv string
		var enc int
		if err := rows.Scan(&c.ID, &c.Rev, &c.Scope, &c.Key, &old, &nv, &enc, &c.Actor, &c.Note, &c.At); err != nil {
			return nil, err
		}
		ctx := settingCtx(slug, c.Scope, c.Key)
		if old.Valid {
			b, err := s.open(ctx, old.String, enc)
			if err != nil {
				return nil, err
			}
			c.Old = b
		}
		b, err := s.open(ctx, nv, enc)
		if err != nil {
			return nil, err
		}
		c.New = b
		out = append(out, c)
	}
	return out, rows.Err()
}

const changeCols = `id, rev, scope, key, old_value, new_value, enc, actor, note, at`

// ChangesSince returns every change after rev, oldest first. Call it only when
// since is behind the current revision. ok is false when the log no longer
// covers that range (it was pruned), so the caller should send a full snapshot.
func (s *Store) ChangesSince(slug string, since int64) (changes []Change, ok bool, err error) {
	var minRev sql.NullInt64
	if err := s.db.QueryRow(`SELECT MIN(rev) FROM changes WHERE app=? AND rev>?`, slug, since).Scan(&minRev); err != nil {
		return nil, false, err
	}
	if !minRev.Valid {
		return nil, false, nil // nothing logged after since: pruned (callers only ask when behind)
	}
	if minRev.Int64 != since+1 {
		return nil, false, nil
	}
	rows, err := s.db.Query(`SELECT `+changeCols+` FROM changes WHERE app=? AND rev>? ORDER BY rev, id`, slug, since)
	if err != nil {
		return nil, false, err
	}
	changes, err = s.scanChanges(slug, rows)
	return changes, err == nil, err
}

// History returns changes newest first. before is a change id to page from
// (0 for the newest). scope filters to one scope's overrides when not empty.
func (s *Store) History(slug string, before int64, limit int) ([]Change, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if before <= 0 {
		before = 1 << 62
	}
	rows, err := s.db.Query(`SELECT `+changeCols+` FROM changes WHERE app=? AND id<? ORDER BY id DESC LIMIT ?`, slug, before, limit)
	if err != nil {
		return nil, err
	}
	return s.scanChanges(slug, rows)
}

// ChangeByID returns one change of an app.
func (s *Store) ChangeByID(slug string, id int64) (*Change, error) {
	rows, err := s.db.Query(`SELECT `+changeCols+` FROM changes WHERE app=? AND id=?`, slug, id)
	if err != nil {
		return nil, err
	}
	cs, err := s.scanChanges(slug, rows)
	if err != nil {
		return nil, err
	}
	if len(cs) == 0 {
		return nil, ErrNotFound
	}
	return &cs[0], nil
}

// EncryptStored encrypts stored values (and their history) of the given keys
// that are still plain, in every scope. Used when a field is or becomes a secret.
func (s *Store) EncryptStored(slug string, keys []string) (int, error) {
	if s.box == nil || len(keys) == 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	n := 0
	for _, k := range keys {
		rows, err := tx.Query(`SELECT scope, value FROM settings WHERE app=? AND key=? AND enc=0`, slug, k)
		if err != nil {
			return 0, err
		}
		type row struct{ scope, value string }
		var rs []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.scope, &r.value); err != nil {
				rows.Close()
				return 0, err
			}
			rs = append(rs, r)
		}
		rows.Close()
		for _, r := range rs {
			v, _ := s.seal(settingCtx(slug, r.scope, k), []byte(r.value))
			if _, err := tx.Exec(`UPDATE settings SET value=?, enc=1 WHERE app=? AND scope=? AND key=?`, v, slug, r.scope, k); err != nil {
				return 0, err
			}
			n++
		}
		crows, err := tx.Query(`SELECT id, scope, old_value, new_value FROM changes WHERE app=? AND key=? AND enc=0`, slug, k)
		if err != nil {
			return 0, err
		}
		type crow struct {
			id    int64
			scope string
			old   sql.NullString
			nv    string
		}
		var cs []crow
		for crows.Next() {
			var c crow
			if err := crows.Scan(&c.id, &c.scope, &c.old, &c.nv); err != nil {
				crows.Close()
				return 0, err
			}
			cs = append(cs, c)
		}
		crows.Close()
		for _, c := range cs {
			ctx := settingCtx(slug, c.scope, k)
			var old any
			if c.old.Valid {
				old, _ = s.seal(ctx, []byte(c.old.String))
			}
			nv, _ := s.seal(ctx, []byte(c.nv))
			if _, err := tx.Exec(`UPDATE changes SET old_value=?, new_value=?, enc=1 WHERE id=?`, old, nv, c.id); err != nil {
				return 0, err
			}
		}
	}
	return n, tx.Commit()
}
