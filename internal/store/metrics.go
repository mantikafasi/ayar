package store

import (
	"errors"
	"time"
)

// Point is one metric sample.
type Point struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
	TS    int64   `json:"ts"` // unix milliseconds
}

// AddMetrics stores samples for an app.
func (s *Store) AddMetrics(app string, pts []Point) error {
	if len(pts) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO metrics(app, name, ts, value) VALUES(?,?,?,?)`)
	if err != nil {
		tx.Rollback()
		return err
	}
	defer stmt.Close()
	for _, p := range pts {
		if _, err := stmt.Exec(app, p.Name, p.TS, p.Value); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// MetricInfo describes one metric series an app has sent.
type MetricInfo struct {
	Name  string  `json:"name"`
	Last  float64 `json:"last"`
	LastT int64   `json:"last_ts"`
	Count int64   `json:"count"`
}

// MetricNames lists an app's series with their latest value.
func (s *Store) MetricNames(app string) ([]MetricInfo, error) {
	rows, err := s.db.Query(`SELECT m.name, COUNT(*), MAX(m.ts),
		(SELECT value FROM metrics x WHERE x.app=m.app AND x.name=m.name ORDER BY ts DESC LIMIT 1)
		FROM metrics m WHERE m.app=? GROUP BY m.name ORDER BY m.name`, app)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MetricInfo{}
	for rows.Next() {
		var mi MetricInfo
		if err := rows.Scan(&mi.Name, &mi.Count, &mi.LastT, &mi.Last); err != nil {
			return nil, err
		}
		out = append(out, mi)
	}
	return out, rows.Err()
}

// Aggregations a query can ask for.
var Aggs = map[string]string{
	"avg":   "AVG(value)",
	"min":   "MIN(value)",
	"max":   "MAX(value)",
	"sum":   "SUM(value)",
	"count": "COUNT(*)",
	"last":  "", // handled separately
}

// Bucket is one aggregated time slot.
type Bucket struct {
	TS    int64   `json:"ts"` // bucket start, unix ms
	Value float64 `json:"v"`
}

// QueryMetric aggregates one series into buckets of step between from and to (unix ms).
// "rate" turns a counter's per-bucket sum into a per-second rate.
func (s *Store) QueryMetric(app, name, agg string, from, to int64, step time.Duration) ([]Bucket, error) {
	stepMs := step.Milliseconds()
	if stepMs <= 0 {
		return nil, errors.New("bad step")
	}
	expr, rate := "", false
	switch agg {
	case "rate":
		expr, rate = "SUM(value)", true
	case "last":
		expr = "(SELECT value FROM metrics y WHERE y.app=? AND y.name=? AND y.ts>=b*? AND y.ts<(b+1)*? ORDER BY ts DESC LIMIT 1)"
	default:
		e, ok := Aggs[agg]
		if !ok || e == "" {
			e = Aggs["avg"]
		}
		expr = e
	}
	// placeholders appear in order: the select expression first, then the subquery
	var args []any
	if agg == "last" {
		args = append(args, app, name, stepMs, stepMs)
	}
	args = append(args, stepMs, app, name, from, to)
	q := `SELECT b, ` + expr + ` FROM (SELECT ts/? AS b, value FROM metrics WHERE app=? AND name=? AND ts>=? AND ts<?) GROUP BY b ORDER BY b`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Bucket{}
	for rows.Next() {
		var b int64
		var v float64
		if err := rows.Scan(&b, &v); err != nil {
			return nil, err
		}
		if rate {
			v = v / step.Seconds()
		}
		out = append(out, Bucket{TS: b * stepMs, Value: v})
	}
	return out, rows.Err()
}

// PruneMetrics deletes samples older than the cutoff.
func (s *Store) PruneMetrics(before time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM metrics WHERE ts<?`, before.UnixMilli())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
