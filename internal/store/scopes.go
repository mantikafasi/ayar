package store

import (
	"database/sql"
	"encoding/json"
	"errors"
)

// Scope is one thing an app's settings can be overridden for.
type Scope struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	AddedBy   string `json:"added_by"`
	CreatedAt int64  `json:"created_at"`
	SeenAt    int64  `json:"seen_at"`
	Overrides int    `json:"overrides"`
}

// UpsertScope adds a scope or updates its name. fromApp also marks it as
// seen now. An empty name keeps the stored one.
func (s *Store) UpsertScope(slug, id, name, actor string, fromApp bool) error {
	t := now()
	seen := int64(0)
	if fromApp {
		seen = t
	}
	_, err := s.db.Exec(`INSERT INTO scopes(app, id, name, added_by, created_at, seen_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(app, id) DO UPDATE SET
			name=CASE WHEN excluded.name<>'' THEN excluded.name ELSE scopes.name END,
			seen_at=CASE WHEN excluded.seen_at>0 THEN excluded.seen_at ELSE scopes.seen_at END`,
		slug, id, name, actor, t, seen)
	return err
}

// Scopes lists an app's scopes with how many overrides each has. Scopes that
// have overrides but no row (made by an older client) are listed too.
func (s *Store) Scopes(slug string) ([]Scope, error) {
	rows, err := s.db.Query(`SELECT id, name, added_by, created_at, seen_at,
		(SELECT COUNT(*) FROM settings st WHERE st.app=sc.app AND st.scope=sc.id)
		FROM scopes sc WHERE app=? ORDER BY CASE WHEN name='' THEN id ELSE name END COLLATE NOCASE, id`, slug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Scope{}
	for rows.Next() {
		var sc Scope
		if err := rows.Scan(&sc.ID, &sc.Name, &sc.AddedBy, &sc.CreatedAt, &sc.SeenAt, &sc.Overrides); err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

// GetScope returns one scope.
func (s *Store) GetScope(slug, id string) (*Scope, error) {
	var sc Scope
	err := s.db.QueryRow(`SELECT id, name, added_by, created_at, seen_at,
		(SELECT COUNT(*) FROM settings st WHERE st.app=? AND st.scope=?)
		FROM scopes WHERE app=? AND id=?`, slug, id, slug, id).
		Scan(&sc.ID, &sc.Name, &sc.AddedBy, &sc.CreatedAt, &sc.SeenAt, &sc.Overrides)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &sc, err
}

// DeleteScope removes a scope row. Remove its overrides first with Apply so
// connected apps hear about it.
func (s *Store) DeleteScope(slug, id string) error {
	_, err := s.db.Exec(`DELETE FROM scopes WHERE app=? AND id=?`, slug, id)
	return err
}

// RunResult is one instance's answer to an action.
type RunResult struct {
	Instance string `json:"instance"`
	OK       bool   `json:"ok"`
	Message  string `json:"message,omitempty"`
	Output   string `json:"output,omitempty"`
	At       int64  `json:"at"`
}

// Run is one press of an action button.
type Run struct {
	ID         int64                      `json:"id"`
	Action     string                     `json:"action"`
	Label      string                     `json:"label"`
	Scope      string                     `json:"scope,omitempty"`
	Params     map[string]json.RawMessage `json:"params"`
	Actor      string                     `json:"actor"`
	Status     string                     `json:"status"` // running, ok, error, timeout
	Message    string                     `json:"message,omitempty"`
	Results    []RunResult                `json:"results"`
	StartedAt  int64                      `json:"started_at"`
	FinishedAt int64                      `json:"finished_at,omitempty"`
}

// CreateRun stores a new run and fills in its id and start time.
func (s *Store) CreateRun(slug string, r *Run) error {
	p, _ := json.Marshal(r.Params)
	res, _ := json.Marshal(r.Results)
	r.StartedAt = now()
	x, err := s.db.Exec(`INSERT INTO action_runs(app, action, label, scope, params, actor, status, message, results, started_at, finished_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		slug, r.Action, r.Label, r.Scope, string(p), r.Actor, r.Status, r.Message, string(res), r.StartedAt, r.FinishedAt)
	if err != nil {
		return err
	}
	r.ID, _ = x.LastInsertId()
	return nil
}

// FinishRun stores a run's outcome.
func (s *Store) FinishRun(r *Run) error {
	res, _ := json.Marshal(r.Results)
	if r.FinishedAt == 0 && r.Status != "running" {
		r.FinishedAt = now()
	}
	_, err := s.db.Exec(`UPDATE action_runs SET status=?, message=?, results=?, finished_at=? WHERE id=?`,
		r.Status, r.Message, string(res), r.FinishedAt, r.ID)
	return err
}

// Runs lists an app's recent runs, newest first.
func (s *Store) Runs(slug string, limit int) ([]Run, error) {
	if limit <= 0 || limit > 200 {
		limit = 30
	}
	rows, err := s.db.Query(`SELECT id, action, label, scope, params, actor, status, message, results, started_at, finished_at
		FROM action_runs WHERE app=? ORDER BY id DESC LIMIT ?`, slug, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		var r Run
		var p, res string
		if err := rows.Scan(&r.ID, &r.Action, &r.Label, &r.Scope, &p, &r.Actor, &r.Status, &r.Message, &res, &r.StartedAt, &r.FinishedAt); err != nil {
			return nil, err
		}
		json.Unmarshal([]byte(p), &r.Params)
		json.Unmarshal([]byte(res), &r.Results)
		if r.Results == nil {
			r.Results = []RunResult{}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// FailStaleRuns marks runs left "running" by a restart as timed out.
func (s *Store) FailStaleRuns() error {
	_, err := s.db.Exec(`UPDATE action_runs SET status='timeout', message='the server restarted before the app answered', finished_at=? WHERE status='running'`, now())
	return err
}
