package store

import (
	"database/sql"
	"errors"
)

// Roles. Admins can do everything; users only reach apps they were given.
const (
	RoleAdmin = "admin"
	RoleUser  = "user"
)

// Access levels on one app, weakest first.
const (
	LevelNone   = ""
	LevelView   = "view"   // read settings, history and stats
	LevelEdit   = "edit"   // also change values and revert
	LevelManage = "manage" // also schema, API key and delete
)

// LevelRank orders access levels; unknown levels rank as none.
func LevelRank(l string) int {
	switch l {
	case LevelView:
		return 1
	case LevelEdit:
		return 2
	case LevelManage:
		return 3
	}
	return 0
}

// User is a dashboard login.
type User struct {
	ID         int64  `json:"id"`
	Username   string `json:"username"`
	Role       string `json:"role"`
	CreatedAt  int64  `json:"created_at"`
	PassHash   string `json:"-"`
	WebAuthnID []byte `json:"-"`
}

// IsAdmin reports whether the user is an admin.
func (u *User) IsAdmin() bool { return u.Role == RoleAdmin }

const userCols = `u.id, u.username, u.role, u.created_at, u.pass_hash, u.webauthn_id`

func scanUser(sc interface{ Scan(...any) error }, extra ...any) (*User, error) {
	u := &User{}
	err := sc.Scan(append([]any{&u.ID, &u.Username, &u.Role, &u.CreatedAt, &u.PassHash, &u.WebAuthnID}, extra...)...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

// CreateUser adds a user with a role.
func (s *Store) CreateUser(username, passHash, role string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`INSERT INTO users(username, pass_hash, role, created_at) VALUES(?,?,?,?)`, username, passHash, role, now())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// SetPassword replaces a user's password hash and signs out their sessions.
func (s *Store) SetPassword(username, passHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE users SET pass_hash=? WHERE username=?`, passHash, username)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	_, err = s.db.Exec(`DELETE FROM sessions WHERE user_id=(SELECT id FROM users WHERE username=?)`, username)
	return err
}

// UserByName looks a user up by name.
func (s *Store) UserByName(username string) (*User, error) {
	return scanUser(s.db.QueryRow(`SELECT `+userCols+` FROM users u WHERE u.username=?`, username))
}

// UserByID looks a user up by id.
func (s *Store) UserByID(id int64) (*User, error) {
	return scanUser(s.db.QueryRow(`SELECT `+userCols+` FROM users u WHERE u.id=?`, id))
}

// UserByWebAuthnID finds the user a passkey's user handle belongs to.
func (s *Store) UserByWebAuthnID(handle []byte) (*User, error) {
	return scanUser(s.db.QueryRow(`SELECT `+userCols+` FROM users u WHERE u.webauthn_id=?`, handle))
}

// SetWebAuthnID stores the random handle passkeys use to name the user.
func (s *Store) SetWebAuthnID(userID int64, handle []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE users SET webauthn_id=? WHERE id=? AND webauthn_id IS NULL`, handle, userID)
	return err
}

// ListUsers returns every user.
func (s *Store) ListUsers() ([]*User, error) {
	rows, err := s.db.Query(`SELECT ` + userCols + ` FROM users u ORDER BY u.username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// CountUsers returns the number of users.
func (s *Store) CountUsers() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

// CountAdmins returns the number of admins.
func (s *Store) CountAdmins() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE role='admin'`).Scan(&n)
	return n, err
}

// SetRole changes a user's role.
func (s *Store) SetRole(id int64, role string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE users SET role=? WHERE id=?`, role, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteUser removes a user with their sessions, passkeys, tokens and access.
func (s *Store) DeleteUser(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM users WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Access returns a user's level on one app (admins are not stored here).
func (s *Store) Access(userID int64, app string) (string, error) {
	var l string
	err := s.db.QueryRow(`SELECT level FROM app_access WHERE user_id=? AND app=?`, userID, app).Scan(&l)
	if errors.Is(err, sql.ErrNoRows) {
		return LevelNone, nil
	}
	return l, err
}

// AccessMap returns app → level for one user.
func (s *Store) AccessMap(userID int64) (map[string]string, error) {
	rows, err := s.db.Query(`SELECT app, level FROM app_access WHERE user_id=?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var a, l string
		if err := rows.Scan(&a, &l); err != nil {
			return nil, err
		}
		out[a] = l
	}
	return out, rows.Err()
}

// SetAccess sets (or with LevelNone removes) a user's level on an app.
func (s *Store) SetAccess(userID int64, app, level string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if level == LevelNone {
		_, err := s.db.Exec(`DELETE FROM app_access WHERE user_id=? AND app=?`, userID, app)
		return err
	}
	_, err := s.db.Exec(`INSERT INTO app_access(user_id, app, level) VALUES(?,?,?)
		ON CONFLICT(user_id, app) DO UPDATE SET level=excluded.level`, userID, app, level)
	return err
}

// Passkey is a stored WebAuthn credential; Data is the library's JSON.
type Passkey struct {
	ID         []byte `json:"-"`
	IDText     string `json:"id"`
	Name       string `json:"name"`
	CreatedAt  int64  `json:"created_at"`
	LastUsedAt int64  `json:"last_used_at"`
	Data       []byte `json:"-"`
}

// AddPasskey stores a credential.
func (s *Store) AddPasskey(userID int64, id []byte, name string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO passkeys(id, user_id, name, data, created_at) VALUES(?,?,?,?,?)`, id, userID, name, string(data), now())
	return err
}

// Passkeys lists a user's credentials.
func (s *Store) Passkeys(userID int64) ([]*Passkey, error) {
	rows, err := s.db.Query(`SELECT id, name, created_at, last_used_at, data FROM passkeys WHERE user_id=? ORDER BY created_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Passkey
	for rows.Next() {
		p := &Passkey{}
		var data string
		if err := rows.Scan(&p.ID, &p.Name, &p.CreatedAt, &p.LastUsedAt, &data); err != nil {
			return nil, err
		}
		p.Data = []byte(data)
		out = append(out, p)
	}
	return out, rows.Err()
}

// UpdatePasskey saves a credential after a sign-in (new sign count, last used).
func (s *Store) UpdatePasskey(id, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE passkeys SET data=?, last_used_at=? WHERE id=?`, string(data), now(), id)
	return err
}

// DeletePasskey removes one of a user's credentials.
func (s *Store) DeletePasskey(userID int64, id []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM passkeys WHERE user_id=? AND id=?`, userID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// CountPasskeys returns user id → number of passkeys.
func (s *Store) CountPasskeys() (map[int64]int, error) {
	rows, err := s.db.Query(`SELECT user_id, COUNT(*) FROM passkeys GROUP BY user_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// Token is a personal API token (only its hash is stored).
type Token struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	CreatedAt  int64  `json:"created_at"`
	LastUsedAt int64  `json:"last_used_at"`
}

// AddToken stores a token hash for a user.
func (s *Store) AddToken(userID int64, name, hash string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`INSERT INTO user_tokens(user_id, name, token_hash, created_at) VALUES(?,?,?,?)`, userID, name, hash, now())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// Tokens lists a user's tokens.
func (s *Store) Tokens(userID int64) ([]Token, error) {
	rows, err := s.db.Query(`SELECT id, name, created_at, last_used_at FROM user_tokens WHERE user_id=? ORDER BY id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Token{}
	for rows.Next() {
		var t Token
		if err := rows.Scan(&t.ID, &t.Name, &t.CreatedAt, &t.LastUsedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// UserByToken finds the user a token hash belongs to and marks it used.
func (s *Store) UserByToken(hash string) (*User, error) {
	u, err := scanUser(s.db.QueryRow(`SELECT `+userCols+` FROM user_tokens t JOIN users u ON u.id=t.user_id WHERE t.token_hash=?`, hash))
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.db.Exec(`UPDATE user_tokens SET last_used_at=? WHERE token_hash=? AND last_used_at<?`, now(), hash, now()-60)
	s.mu.Unlock()
	return u, nil
}

// DeleteToken removes one of a user's tokens.
func (s *Store) DeleteToken(userID, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM user_tokens WHERE user_id=? AND id=?`, userID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
