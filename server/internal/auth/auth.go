// Package auth: accounts, passwords, sessions, brute-force protection.
// Threat model: every request is treated as a possible attack; nothing is trusted
// until the server has checked the session token.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"

	"portal/internal/audit"
)

var (
	ErrBadCredentials = errors.New("bad_credentials")
	ErrLocked         = errors.New("locked")
	ErrNoSession      = errors.New("no_session")
)

const (
	SessionTTL    = 12 * time.Hour
	maxFailures   = 5                // failures per window before lock
	failureWindow = 15 * time.Minute // counting window
	lockDuration  = 15 * time.Minute
)

type User struct {
	ID       int64  `json:"id"`
	Login    string `json:"login"`
	Name     string `json:"name"`
	IsAdmin  bool   `json:"isAdmin"`
	Language string `json:"language"`
}

// Authenticator is the only thing other modules need from auth.
type Authenticator interface {
	UserBySession(token string) (User, error)
	UserByID(id int64) (User, error)
}

type Service struct {
	db    *sql.DB
	audit audit.Journal
	mu    sync.Mutex
	fails map[string][]time.Time // key: login or ip
	locks map[string]time.Time
}

func New(db *sql.DB, j audit.Journal) (*Service, error) {
	_, err := db.Exec(`
	CREATE TABLE IF NOT EXISTS users(id INTEGER PRIMARY KEY, login TEXT UNIQUE NOT NULL, name TEXT NOT NULL,
		pass_hash TEXT NOT NULL, is_admin INTEGER NOT NULL DEFAULT 0, language TEXT NOT NULL DEFAULT 'en',
		disabled INTEGER NOT NULL DEFAULT 0);
	CREATE TABLE IF NOT EXISTS sessions(token_hash TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id),
		created INTEGER NOT NULL, expires INTEGER NOT NULL, ip TEXT);`)
	return &Service{db: db, audit: j, fails: map[string][]time.Time{}, locks: map[string]time.Time{}}, err
}

// ---- passwords (Argon2id) ----

func hashPassword(pw string) string {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	h := argon2.IDKey([]byte(pw), salt, 2, 64*1024, 2, 32)
	return "argon2id$" + base64.RawStdEncoding.EncodeToString(salt) + "$" + base64.RawStdEncoding.EncodeToString(h)
}

func checkPassword(stored, pw string) bool {
	p := strings.Split(stored, "$")
	if len(p) != 3 || p[0] != "argon2id" {
		return false
	}
	salt, e1 := base64.RawStdEncoding.DecodeString(p[1])
	want, e2 := base64.RawStdEncoding.DecodeString(p[2])
	if e1 != nil || e2 != nil {
		return false
	}
	got := argon2.IDKey([]byte(pw), salt, 2, 64*1024, 2, 32)
	return subtle.ConstantTimeCompare(got, want) == 1
}

// dummy hash so that unknown logins cost the same time as known ones
var dummyHash = hashPassword("dummy-password-for-timing")

func (s *Service) CreateUser(login, name, pw string, admin bool, lang string) (int64, error) {
	login = strings.ToLower(strings.TrimSpace(login))
	if len(login) < 2 || len(login) > 64 || len(pw) < 10 {
		return 0, errors.New("login 2-64 chars, password at least 10 chars")
	}
	r, err := s.db.Exec(`INSERT INTO users(login,name,pass_hash,is_admin,language) VALUES(?,?,?,?,?)`,
		login, name, hashPassword(pw), admin, lang)
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

// ---- brute force ----

func (s *Service) locked(keys ...string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for _, k := range keys {
		if t, ok := s.locks[k]; ok && now.Before(t) {
			return true
		}
	}
	return false
}

func (s *Service) fail(keys ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for _, k := range keys {
		var kept []time.Time
		for _, t := range s.fails[k] {
			if now.Sub(t) < failureWindow {
				kept = append(kept, t)
			}
		}
		kept = append(kept, now)
		s.fails[k] = kept
		if len(kept) >= maxFailures {
			s.locks[k] = now.Add(lockDuration)
		}
	}
}

func (s *Service) clear(key string) {
	s.mu.Lock()
	delete(s.fails, key)
	s.mu.Unlock()
}

// ---- login / sessions ----

func tokenHash(t string) string { h := sha256.Sum256([]byte(t)); return hex.EncodeToString(h[:]) }

func (s *Service) Login(ctx context.Context, login, pw, ip string) (string, User, error) {
	login = strings.ToLower(strings.TrimSpace(login))
	kl, ki := "login:"+login, "ip:"+ip
	if s.locked(kl, ki) {
		s.audit.Log(0, "login", login, "refused_locked", ip)
		return "", User{}, ErrLocked
	}
	var u User
	var hash string
	var disabled bool
	err := s.db.QueryRowContext(ctx, `SELECT id,login,name,is_admin,language,pass_hash,disabled FROM users WHERE login=?`, login).
		Scan(&u.ID, &u.Login, &u.Name, &u.IsAdmin, &u.Language, &hash, &disabled)
	if err != nil {
		checkPassword(dummyHash, pw)
		s.fail(kl, ki)
		s.audit.Log(0, "login", login, "refused_bad_credentials", ip)
		return "", User{}, ErrBadCredentials
	}
	if !checkPassword(hash, pw) || disabled {
		s.fail(kl, ki)
		s.audit.Log(u.ID, "login", login, "refused_bad_credentials", ip)
		return "", User{}, ErrBadCredentials
	}
	s.clear(kl)
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	token := base64.RawURLEncoding.EncodeToString(raw)
	now := time.Now()
	_, err = s.db.ExecContext(ctx, `INSERT INTO sessions(token_hash,user_id,created,expires,ip) VALUES(?,?,?,?,?)`,
		tokenHash(token), u.ID, now.Unix(), now.Add(SessionTTL).Unix(), ip)
	if err != nil {
		return "", User{}, err
	}
	s.audit.Log(u.ID, "login", login, "ok", ip)
	return token, u, nil
}

func (s *Service) UserBySession(token string) (User, error) {
	if token == "" || len(token) > 100 {
		return User{}, ErrNoSession
	}
	var u User
	err := s.db.QueryRow(`SELECT u.id,u.login,u.name,u.is_admin,u.language FROM sessions s JOIN users u ON u.id=s.user_id
		WHERE s.token_hash=? AND s.expires>? AND u.disabled=0`, tokenHash(token), time.Now().Unix()).
		Scan(&u.ID, &u.Login, &u.Name, &u.IsAdmin, &u.Language)
	if err != nil {
		return User{}, ErrNoSession
	}
	return u, nil
}

func (s *Service) UserByID(id int64) (User, error) {
	var u User
	err := s.db.QueryRow(`SELECT id,login,name,is_admin,language FROM users WHERE id=?`, id).
		Scan(&u.ID, &u.Login, &u.Name, &u.IsAdmin, &u.Language)
	return u, err
}

func (s *Service) ListUsers() ([]User, error) {
	rows, err := s.db.Query(`SELECT id,login,name,is_admin,language FROM users WHERE disabled=0 ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Login, &u.Name, &u.IsAdmin, &u.Language); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Service) Logout(token string) {
	_, _ = s.db.Exec(`DELETE FROM sessions WHERE token_hash=?`, tokenHash(token))
}

// RevokeAll ends every session of a user (e.g. stolen device).
func (s *Service) RevokeAll(userID int64) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE user_id=?`, userID)
	return err
}

func (s *Service) SetLanguage(userID int64, lang string) error {
	_, err := s.db.Exec(`UPDATE users SET language=? WHERE id=?`, lang, userID)
	return err
}

// NameOf returns the display name (used by other modules through a small interface).
func (s *Service) NameOf(id int64) string {
	u, err := s.UserByID(id)
	if err != nil {
		return "#" + strconv.FormatInt(id, 10)
	}
	return u.Name
}

// LanguageOf returns the user's interface language (live translation shows subtitles in it).
func (s *Service) LanguageOf(id int64) string {
	u, err := s.UserByID(id)
	if err != nil || u.Language == "" {
		return "en"
	}
	return u.Language
}
