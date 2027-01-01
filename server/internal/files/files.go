// Package files: attachments stored on the company server. Access = chat membership.
package files

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"portal/internal/audit"
	"portal/internal/chat"
)

const MaxSize = 50 << 20 // 50 MB per file in the trial

type File struct {
	ID     int64
	ChatID int64
	Owner  int64
	Name   string
	Mime   string
	Size   int64
	Path   string
}

type Service struct {
	db    *sql.DB
	dir   string
	mem   chat.Membership
	audit audit.Journal
}

func New(db *sql.DB, dir string, mem chat.Membership, j audit.Journal) (*Service, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS files(id INTEGER PRIMARY KEY, chat_id INTEGER NOT NULL, owner INTEGER NOT NULL,
		name TEXT NOT NULL, mime TEXT NOT NULL, size INTEGER NOT NULL, path TEXT NOT NULL, created INTEGER NOT NULL)`)
	return &Service{db: db, dir: dir, mem: mem, audit: j}, err
}

func cleanName(n string) string {
	n = filepath.Base(strings.ReplaceAll(n, "\\", "/"))
	n = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, n)
	if n == "" || n == "." || n == ".." {
		n = "file"
	}
	if len(n) > 180 {
		n = n[:180]
	}
	return n
}

// Save stores the upload under a random name (never the user's name) and returns its record.
func (s *Service) Save(userID, chatID int64, name, mime string, r io.Reader) (File, error) {
	if !s.mem.IsMember(chatID, userID) {
		s.audit.Log(userID, "file.upload", "", "refused_not_member", "")
		return File{}, chat.ErrForbidden
	}
	rnd := make([]byte, 16)
	_, _ = rand.Read(rnd)
	path := filepath.Join(s.dir, hex.EncodeToString(rnd))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return File{}, err
	}
	n, err := io.Copy(f, io.LimitReader(r, MaxSize+1))
	f.Close()
	if err != nil || n > MaxSize || n == 0 {
		os.Remove(path)
		if err == nil {
			err = errors.New("file empty or too large")
		}
		return File{}, err
	}
	if mime == "" || len(mime) > 100 {
		mime = "application/octet-stream"
	}
	fl := File{ChatID: chatID, Owner: userID, Name: cleanName(name), Mime: mime, Size: n, Path: path}
	res, err := s.db.Exec(`INSERT INTO files(chat_id,owner,name,mime,size,path,created) VALUES(?,?,?,?,?,?,?)`,
		fl.ChatID, fl.Owner, fl.Name, fl.Mime, fl.Size, fl.Path, time.Now().Unix())
	if err != nil {
		os.Remove(path)
		return File{}, err
	}
	fl.ID, _ = res.LastInsertId()
	return fl, nil
}

// Open checks that the user is a member of the file's chat.
func (s *Service) Open(userID, fileID int64) (File, *os.File, error) {
	var fl File
	err := s.db.QueryRow(`SELECT id,chat_id,owner,name,mime,size,path FROM files WHERE id=?`, fileID).
		Scan(&fl.ID, &fl.ChatID, &fl.Owner, &fl.Name, &fl.Mime, &fl.Size, &fl.Path)
	if err != nil || !s.mem.IsMember(fl.ChatID, userID) {
		s.audit.Log(userID, "file.read", "", "refused", "")
		return File{}, nil, chat.ErrForbidden
	}
	f, err := os.Open(fl.Path)
	return fl, f, err
}

// PathFor is used by the recording module (same process, rights already checked).
func (s *Service) PathFor(fileID int64) (string, error) {
	var p string
	err := s.db.QueryRow(`SELECT path FROM files WHERE id=?`, fileID).Scan(&p)
	return p, err
}
