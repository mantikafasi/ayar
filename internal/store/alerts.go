package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"
)

// ErrNameTaken is returned when a notification channel name is already used.
var ErrNameTaken = errors.New("a channel with this name already exists")

// rfc3339 formats a unix time for the alerts API; zero becomes null.
func rfc3339(t int64) any {
	if t == 0 {
		return nil
	}
	return time.Unix(t, 0).UTC().Format(time.RFC3339)
}

// Channel is a place alert messages go to. URL is never sent to browsers.
type Channel struct {
	ID        int64
	Name      string
	Kind      string // discord, slack, webhook
	URL       string
	CreatedAt int64
}

type channelConfig struct {
	URL string `json:"url"`
}

func channelCtx(id int64) string { return "channel\x00" + strconv.FormatInt(id, 10) }

func (s *Store) sealChannel(id int64, url string) (string, int) {
	b, _ := json.Marshal(channelConfig{URL: url})
	return s.seal(channelCtx(id), b)
}

func (s *Store) scanChannel(sc interface{ Scan(...any) error }) (*Channel, error) {
	c := &Channel{}
	var cfg string
	var enc int
	if err := sc.Scan(&c.ID, &c.Name, &c.Kind, &cfg, &enc, &c.CreatedAt); err != nil {
		return nil, err
	}
	plain, err := s.open(channelCtx(c.ID), cfg, enc)
	if err != nil {
		return nil, err
	}
	var cc channelConfig
	if err := json.Unmarshal(plain, &cc); err != nil {
		return nil, err
	}
	c.URL = cc.URL
	return c, nil
}

const channelCols = `id, name, kind, CAST(config AS TEXT), enc, created_at`

// CreateChannel stores a channel, encrypting its URL when a box is set.
func (s *Store) CreateChannel(name, kind, url string) (*Channel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM notify_channels WHERE name=?`, name).Scan(&n); err != nil {
		return nil, err
	}
	if n > 0 {
		return nil, ErrNameTaken
	}
	t := now()
	res, err := tx.Exec(`INSERT INTO notify_channels(name, kind, config, enc, created_at) VALUES(?,?,'',0,?)`, name, kind, t)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	cfg, enc := s.sealChannel(id, url)
	if _, err := tx.Exec(`UPDATE notify_channels SET config=?, enc=? WHERE id=?`, cfg, enc, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &Channel{ID: id, Name: name, Kind: kind, URL: url, CreatedAt: t}, nil
}

// Channels lists every channel by name.
func (s *Store) Channels() ([]*Channel, error) {
	rows, err := s.db.Query(`SELECT ` + channelCols + ` FROM notify_channels ORDER BY name COLLATE NOCASE, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Channel{}
	for rows.Next() {
		c, err := s.scanChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetChannel returns one channel.
func (s *Store) GetChannel(id int64) (*Channel, error) {
	c, err := s.scanChannel(s.db.QueryRow(`SELECT `+channelCols+` FROM notify_channels WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return c, err
}

// UpdateChannel changes a channel's name and/or URL (nil leaves it).
func (s *Store) UpdateChannel(id int64, name, url *string) (*Channel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	c, err := s.scanChannel(tx.QueryRow(`SELECT `+channelCols+` FROM notify_channels WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if name != nil && *name != c.Name {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM notify_channels WHERE name=? AND id<>?`, *name, id).Scan(&n); err != nil {
			return nil, err
		}
		if n > 0 {
			return nil, ErrNameTaken
		}
		c.Name = *name
	}
	if url != nil {
		c.URL = *url
	}
	cfg, enc := s.sealChannel(id, c.URL)
	if _, err := tx.Exec(`UPDATE notify_channels SET name=?, config=?, enc=? WHERE id=?`, c.Name, cfg, enc, id); err != nil {
		return nil, err
	}
	return c, tx.Commit()
}

// DeleteChannel removes a channel and takes it off every rule.
func (s *Store) DeleteChannel(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM notify_channels WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	rows, err := tx.Query(`SELECT id, channels FROM alert_rules`)
	if err != nil {
		return err
	}
	type upd struct {
		id  int64
		chs string
	}
	var ups []upd
	for rows.Next() {
		var rid int64
		var raw string
		if err := rows.Scan(&rid, &raw); err != nil {
			rows.Close()
			return err
		}
		var ids []int64
		json.Unmarshal([]byte(raw), &ids)
		keep := []int64{}
		for _, c := range ids {
			if c != id {
				keep = append(keep, c)
			}
		}
		if len(keep) != len(ids) {
			b, _ := json.Marshal(keep)
			ups = append(ups, upd{rid, string(b)})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, u := range ups {
		if _, err := tx.Exec(`UPDATE alert_rules SET channels=? WHERE id=?`, u.chs, u.id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// EncryptChannels seals channel URLs stored in plain text before a secret
// key was set. It returns how many it sealed.
func (s *Store) EncryptChannels() (int, error) {
	if s.box == nil {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT ` + channelCols + ` FROM notify_channels WHERE enc=0`)
	if err != nil {
		return 0, err
	}
	var plain []*Channel
	for rows.Next() {
		c, err := s.scanChannel(rows)
		if err != nil {
			rows.Close()
			return 0, err
		}
		plain = append(plain, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, c := range plain {
		cfg, enc := s.sealChannel(c.ID, c.URL)
		if _, err := s.db.Exec(`UPDATE notify_channels SET config=?, enc=? WHERE id=?`, cfg, enc, c.ID); err != nil {
			return 0, err
		}
	}
	return len(plain), nil
}

// Rule states.
const (
	AlertOK     = "ok"
	AlertFiring = "firing"
)

// Rule is an alert on an app's metrics or presence.
type Rule struct {
	ID         int64
	App        string
	Name       string
	Kind       string // metric, offline
	Metric     string
	Agg        string
	Op         string
	Threshold  float64
	ForSecs    int64
	Channels   []int64
	Enabled    bool
	State      string
	StateSince int64
	LastValue  *float64
	LastEval   int64
	CreatedBy  string
	CreatedAt  int64
}

// MarshalJSON writes the rule as the alerts API describes it.
func (r *Rule) MarshalJSON() ([]byte, error) {
	chs := r.Channels
	if chs == nil {
		chs = []int64{}
	}
	return json.Marshal(map[string]any{
		"id": r.ID, "app": r.App, "name": r.Name, "kind": r.Kind, "metric": r.Metric, "agg": r.Agg, "op": r.Op,
		"threshold": r.Threshold, "for_secs": r.ForSecs, "channels": chs, "enabled": r.Enabled,
		"state": r.State, "state_since": rfc3339(r.StateSince), "last_value": r.LastValue,
		"last_eval": rfc3339(r.LastEval), "created_by": r.CreatedBy, "created_at": rfc3339(r.CreatedAt),
	})
}

const ruleCols = `id, app, name, kind, metric, agg, op, threshold, for_secs, channels, enabled, state, state_since, last_value, last_eval, created_by, created_at`

func scanRule(sc interface{ Scan(...any) error }) (*Rule, error) {
	r := &Rule{}
	var chs string
	var last sql.NullFloat64
	err := sc.Scan(&r.ID, &r.App, &r.Name, &r.Kind, &r.Metric, &r.Agg, &r.Op, &r.Threshold, &r.ForSecs, &chs,
		&r.Enabled, &r.State, &r.StateSince, &last, &r.LastEval, &r.CreatedBy, &r.CreatedAt)
	if err != nil {
		return nil, err
	}
	json.Unmarshal([]byte(chs), &r.Channels)
	if r.Channels == nil {
		r.Channels = []int64{}
	}
	if last.Valid {
		v := last.Float64
		r.LastValue = &v
	}
	return r, nil
}

func (s *Store) queryRules(q string, args ...any) ([]*Rule, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Rule{}
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Rules lists an app's alert rules.
func (s *Store) Rules(app string) ([]*Rule, error) {
	return s.queryRules(`SELECT `+ruleCols+` FROM alert_rules WHERE app=? ORDER BY name COLLATE NOCASE, id`, app)
}

// AllRules lists the rules of every app that still exists.
func (s *Store) AllRules() ([]*Rule, error) {
	return s.queryRules(`SELECT ` + ruleCols + ` FROM alert_rules WHERE app IN (SELECT slug FROM apps) ORDER BY app, id`)
}

// CountRules returns how many rules an app has.
func (s *Store) CountRules(app string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM alert_rules WHERE app=?`, app).Scan(&n)
	return n, err
}

// GetRule returns one of an app's rules.
func (s *Store) GetRule(app string, id int64) (*Rule, error) {
	r, err := scanRule(s.db.QueryRow(`SELECT `+ruleCols+` FROM alert_rules WHERE app=? AND id=?`, app, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return r, err
}

func lastValueArg(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

// CreateRule stores a rule and fills in its id, state and times.
func (s *Store) CreateRule(r *Rule) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	chs, _ := json.Marshal(r.Channels)
	t := now()
	r.State, r.StateSince, r.LastValue, r.LastEval, r.CreatedAt = AlertOK, t, nil, 0, t
	res, err := s.db.Exec(`INSERT INTO alert_rules(app, name, kind, metric, agg, op, threshold, for_secs, channels, enabled, state, state_since, last_value, last_eval, created_by, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,NULL,0,?,?)`,
		r.App, r.Name, r.Kind, r.Metric, r.Agg, r.Op, r.Threshold, r.ForSecs, string(chs), r.Enabled, r.State, r.StateSince, r.CreatedBy, r.CreatedAt)
	if err != nil {
		return err
	}
	r.ID, _ = res.LastInsertId()
	return nil
}

// UpdateRule stores a rule's settings and resets its state to ok.
func (s *Store) UpdateRule(r *Rule) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	chs, _ := json.Marshal(r.Channels)
	t := now()
	r.State, r.StateSince, r.LastValue, r.LastEval = AlertOK, t, nil, 0
	res, err := s.db.Exec(`UPDATE alert_rules SET name=?, kind=?, metric=?, agg=?, op=?, threshold=?, for_secs=?, channels=?, enabled=?,
		state=?, state_since=?, last_value=NULL, last_eval=0 WHERE app=? AND id=?`,
		r.Name, r.Kind, r.Metric, r.Agg, r.Op, r.Threshold, r.ForSecs, string(chs), r.Enabled, r.State, r.StateSince, r.App, r.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteRule removes a rule and its events.
func (s *Store) DeleteRule(app string, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM alert_rules WHERE app=? AND id=?`, app, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetRuleEval records one evaluation: the state (with since when) and value.
func (s *Store) SetRuleEval(id int64, state string, since int64, value *float64, at int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE alert_rules SET state=?, state_since=?, last_value=?, last_eval=? WHERE id=?`,
		state, since, lastValueArg(value), at, id)
	return err
}

// AlertEvent is one change of a rule's state.
type AlertEvent struct {
	ID       int64
	RuleID   int64
	RuleName string
	App      string
	State    string
	Value    *float64
	Message  string
	Sent     string // "" while sending, "ok" when every send worked, else what failed
	At       int64
}

// MarshalJSON writes the event as the alerts API describes it.
func (e *AlertEvent) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]any{
		"id": e.ID, "rule_id": e.RuleID, "rule_name": e.RuleName, "state": e.State, "value": e.Value,
		"message": e.Message, "sent": e.Sent == "ok", "at": rfc3339(e.At),
	})
}

// AddAlertEvent stores an event and fills in its id.
func (s *Store) AddAlertEvent(e *AlertEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.At == 0 {
		e.At = now()
	}
	res, err := s.db.Exec(`INSERT INTO alert_events(rule_id, app, state, value, message, sent, at) VALUES(?,?,?,?,?,?,?)`,
		e.RuleID, e.App, e.State, lastValueArg(e.Value), e.Message, e.Sent, e.At)
	if err != nil {
		return err
	}
	e.ID, _ = res.LastInsertId()
	return nil
}

// SetAlertEventSent records how sending an event's messages went.
func (s *Store) SetAlertEventSent(id int64, sent string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE alert_events SET sent=? WHERE id=?`, sent, id)
	return err
}

// AlertEvents lists an app's events, newest first.
func (s *Store) AlertEvents(app string, limit int) ([]*AlertEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT e.id, e.rule_id, COALESCE(r.name,''), e.app, e.state, e.value, e.message, e.sent, e.at
		FROM alert_events e LEFT JOIN alert_rules r ON r.id=e.rule_id WHERE e.app=? ORDER BY e.id DESC LIMIT ?`, app, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AlertEvent{}
	for rows.Next() {
		e := &AlertEvent{}
		var v sql.NullFloat64
		if err := rows.Scan(&e.ID, &e.RuleID, &e.RuleName, &e.App, &e.State, &v, &e.Message, &e.Sent, &e.At); err != nil {
			return nil, err
		}
		if v.Valid {
			f := v.Float64
			e.Value = &f
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// AggregateMetric folds one series between from and to (unix ms, inclusive)
// with avg, min, max, sum or last. It returns nil when there are no samples.
func (s *Store) AggregateMetric(app, name, agg string, from, to int64) (*float64, error) {
	var v sql.NullFloat64
	var err error
	if agg == "last" {
		err = s.db.QueryRow(`SELECT value FROM metrics WHERE app=? AND name=? AND ts>=? AND ts<=? ORDER BY ts DESC LIMIT 1`,
			app, name, from, to).Scan(&v)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
	} else {
		expr, ok := Aggs[agg]
		if !ok || expr == "" || agg == "count" {
			return nil, errors.New("bad aggregation " + agg)
		}
		err = s.db.QueryRow(`SELECT `+expr+` FROM metrics WHERE app=? AND name=? AND ts>=? AND ts<=?`, app, name, from, to).Scan(&v)
	}
	if err != nil || !v.Valid {
		return nil, err
	}
	f := v.Float64
	return &f, nil
}
