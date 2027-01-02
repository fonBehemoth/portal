// Package chat: chats, members, messages, real-time delivery.
// Every read and write is checked against membership on the server.
package chat

import (
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"

	"portal/internal/audit"
)

var ErrForbidden = errors.New("forbidden")

const MaxTextLen = 8000

type Chat struct {
	ID      int64   `json:"id"`
	Title   string  `json:"title"`
	Kind    string  `json:"kind"` // direct | group
	Members []int64 `json:"members"`
}

type Message struct {
	ID        int64  `json:"id"`
	ChatID    int64  `json:"chatId"`
	SenderID  int64  `json:"senderId"`
	Kind      string `json:"kind"` // text | file | system
	Text      string `json:"text"`
	FileID    int64  `json:"fileId,omitempty"`
	FileName  string `json:"fileName,omitempty"`
	CreatedAt int64  `json:"createdAt"`
}

// Membership is what other modules (files, calls, recording) use to ask "may this user act in this chat?"
type Membership interface {
	IsMember(chatID, userID int64) bool
	Members(chatID int64) []int64
}

// Poster lets other modules put a message into a chat (e.g. "recording started").
type Poster interface {
	Post(m Message) (Message, error)
}

type Service struct {
	db    *sql.DB
	audit audit.Journal
	hub   *Hub
}

func New(db *sql.DB, j audit.Journal) (*Service, error) {
	_, err := db.Exec(`
	CREATE TABLE IF NOT EXISTS chats(id INTEGER PRIMARY KEY, title TEXT NOT NULL, kind TEXT NOT NULL, created INTEGER NOT NULL);
	CREATE TABLE IF NOT EXISTS chat_members(chat_id INTEGER NOT NULL REFERENCES chats(id), user_id INTEGER NOT NULL,
		PRIMARY KEY(chat_id,user_id));
	CREATE TABLE IF NOT EXISTS messages(id INTEGER PRIMARY KEY, chat_id INTEGER NOT NULL REFERENCES chats(id),
		sender_id INTEGER NOT NULL, kind TEXT NOT NULL, text TEXT NOT NULL, file_id INTEGER, file_name TEXT, created INTEGER NOT NULL);
	CREATE INDEX IF NOT EXISTS messages_chat ON messages(chat_id,id);`)
	if err != nil {
		return nil, err
	}
	// full-text search index over message texts and transcripts (SQLite FTS5, part of SQLite itself)
	_, err = db.Exec(`
	DROP TRIGGER IF EXISTS messages_fts_ins;
	DROP TABLE IF EXISTS messages_fts;
	CREATE VIRTUAL TABLE IF NOT EXISTS messages_search USING fts5(text, tokenize='unicode61 remove_diacritics 2');
	CREATE TRIGGER IF NOT EXISTS messages_search_ins AFTER INSERT ON messages BEGIN
		INSERT INTO messages_search(rowid, text) VALUES (new.id, CASE WHEN new.kind='system' AND new.text LIKE 'transcript:%' THEN substr(new.text, 12)
			WHEN new.kind='text' THEN new.text ELSE COALESCE(new.file_name,'') END);
	END;`)
	if err != nil {
		return nil, err
	}
	var indexed, total int
	db.QueryRow(`SELECT count(*) FROM messages_search`).Scan(&indexed)
	db.QueryRow(`SELECT count(*) FROM messages`).Scan(&total)
	if indexed < total { // first start after the update: index old messages once
		db.Exec(`DELETE FROM messages_search`)
		db.Exec(`INSERT INTO messages_search(rowid, text) SELECT id, CASE WHEN kind='system' AND text LIKE 'transcript:%' THEN substr(text, 12)
			WHEN kind='text' THEN text ELSE COALESCE(file_name,'') END FROM messages`)
	}
	return &Service{db: db, audit: j, hub: NewHub()}, nil
}

func (s *Service) Hub() *Hub { return s.hub }

func (s *Service) IsMember(chatID, userID int64) bool {
	var one int
	return s.db.QueryRow(`SELECT 1 FROM chat_members WHERE chat_id=? AND user_id=?`, chatID, userID).Scan(&one) == nil
}

func (s *Service) Members(chatID int64) []int64 {
	rows, err := s.db.Query(`SELECT user_id FROM chat_members WHERE chat_id=?`, chatID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			out = append(out, id)
		}
	}
	return out
}

func (s *Service) Create(creator int64, title, kind string, members []int64) (Chat, error) {
	title = strings.TrimSpace(title)
	if kind != "direct" && kind != "group" {
		return Chat{}, errors.New("bad kind")
	}
	if len(title) == 0 || len(title) > 200 {
		return Chat{}, errors.New("bad title")
	}
	set := map[int64]bool{creator: true}
	for _, m := range members {
		set[m] = true
	}
	if kind == "direct" && len(set) != 2 {
		return Chat{}, errors.New("direct chat needs exactly 2 people")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Chat{}, err
	}
	defer tx.Rollback()
	r, err := tx.Exec(`INSERT INTO chats(title,kind,created) VALUES(?,?,?)`, title, kind, time.Now().Unix())
	if err != nil {
		return Chat{}, err
	}
	id, _ := r.LastInsertId()
	c := Chat{ID: id, Title: title, Kind: kind}
	for m := range set {
		var exists int
		if tx.QueryRow(`SELECT 1 FROM users WHERE id=? AND disabled=0`, m).Scan(&exists) != nil {
			return Chat{}, errors.New("unknown member")
		}
		if _, err := tx.Exec(`INSERT INTO chat_members(chat_id,user_id) VALUES(?,?)`, id, m); err != nil {
			return Chat{}, err
		}
		c.Members = append(c.Members, m)
	}
	if err := tx.Commit(); err != nil {
		return Chat{}, err
	}
	s.hub.Broadcast(c.Members, Event{Type: "chat", Chat: &c})
	return c, nil
}

func (s *Service) ListFor(userID int64) ([]Chat, error) {
	rows, err := s.db.Query(`SELECT c.id,c.title,c.kind FROM chats c JOIN chat_members m ON m.chat_id=c.id WHERE m.user_id=? ORDER BY c.id`, userID)
	if err != nil {
		return nil, err
	}
	var out []Chat
	for rows.Next() {
		var c Chat
		if err := rows.Scan(&c.ID, &c.Title, &c.Kind); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, c)
	}
	rows.Close()
	for i := range out {
		out[i].Members = s.Members(out[i].ID)
	}
	return out, nil
}

func (s *Service) History(userID, chatID, beforeID int64, limit int) ([]Message, error) {
	if !s.IsMember(chatID, userID) {
		s.audit.Log(userID, "chat.history", itoa(chatID), "refused_not_member", "")
		return nil, ErrForbidden
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if beforeID <= 0 {
		beforeID = 1 << 62
	}
	rows, err := s.db.Query(`SELECT id,chat_id,sender_id,kind,text,COALESCE(file_id,0),COALESCE(file_name,''),created
		FROM messages WHERE chat_id=? AND id<? ORDER BY id DESC LIMIT ?`, chatID, beforeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.ChatID, &m.SenderID, &m.Kind, &m.Text, &m.FileID, &m.FileName, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

type Hit struct {
	Message
	ChatTitle string `json:"chatTitle"`
	Snippet   string `json:"snippet"`
}

// Search finds messages and transcripts, only in chats the user is a member of.
func (s *Service) Search(userID int64, q string) ([]Hit, error) {
	q = strings.TrimSpace(q)
	if len(q) < 2 || len(q) > 200 {
		return nil, errors.New("bad query")
	}
	// every word is searched as a prefix ("постав" finds "поставщик"); user input never becomes FTS syntax
	var terms []string
	for _, w := range strings.Fields(q) {
		w = strings.Map(func(r rune) rune {
			if r == '"' || r == '*' {
				return -1
			}
			return r
		}, w)
		if w != "" {
			terms = append(terms, `"`+w+`"*`)
		}
	}
	if len(terms) == 0 {
		return nil, errors.New("bad query")
	}
	rows, err := s.db.Query(`SELECT m.id,m.chat_id,m.sender_id,m.kind,m.text,COALESCE(m.file_id,0),COALESCE(m.file_name,''),m.created,c.title,
			snippet(messages_search, 0, '[', ']', '…', 12)
		FROM messages_search JOIN messages m ON m.id=messages_search.rowid JOIN chats c ON c.id=m.chat_id
		JOIN chat_members cm ON cm.chat_id=m.chat_id AND cm.user_id=?
		WHERE messages_search MATCH ? ORDER BY m.id DESC LIMIT 50`, userID, strings.Join(terms, " "))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Hit
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.ID, &h.ChatID, &h.SenderID, &h.Kind, &h.Text, &h.FileID, &h.FileName, &h.CreatedAt, &h.ChatTitle, &h.Snippet); err != nil {
			return nil, err
		}
		h.Text = "" // the snippet is enough for the list
		out = append(out, h)
	}
	return out, rows.Err()
}

// Get returns one message and its chat title, only for members of that chat.
func (s *Service) Get(userID, messageID int64) (Message, string, error) {
	var m Message
	var title string
	err := s.db.QueryRow(`SELECT m.id,m.chat_id,m.sender_id,m.kind,m.text,COALESCE(m.file_id,0),COALESCE(m.file_name,''),m.created,c.title
		FROM messages m JOIN chats c ON c.id=m.chat_id WHERE m.id=?`, messageID).
		Scan(&m.ID, &m.ChatID, &m.SenderID, &m.Kind, &m.Text, &m.FileID, &m.FileName, &m.CreatedAt, &title)
	if err != nil || !s.IsMember(m.ChatID, userID) {
		s.audit.Log(userID, "chat.get", itoa(messageID), "refused", "")
		return Message{}, "", ErrForbidden
	}
	return m, title, nil
}

// Send is called for user messages: checks membership and size.
func (s *Service) Send(userID, chatID int64, text string) (Message, error) {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > MaxTextLen {
		return Message{}, errors.New("bad text")
	}
	if !s.IsMember(chatID, userID) {
		s.audit.Log(userID, "chat.send", itoa(chatID), "refused_not_member", "")
		return Message{}, ErrForbidden
	}
	return s.Post(Message{ChatID: chatID, SenderID: userID, Kind: "text", Text: text})
}

// Post stores and delivers a message. Callers must have checked rights.
func (s *Service) Post(m Message) (Message, error) {
	m.CreatedAt = time.Now().UnixMilli()
	r, err := s.db.Exec(`INSERT INTO messages(chat_id,sender_id,kind,text,file_id,file_name,created) VALUES(?,?,?,?,?,?,?)`,
		m.ChatID, m.SenderID, m.Kind, m.Text, nullInt(m.FileID), m.FileName, m.CreatedAt)
	if err != nil {
		return Message{}, err
	}
	m.ID, _ = r.LastInsertId()
	s.hub.Broadcast(s.Members(m.ChatID), Event{Type: "message", Message: &m})
	return m, nil
}

func nullInt(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}

func itoa(v int64) string { return strconvFormat(v) }

// ---- real-time hub ----

type Event struct {
	Type    string   `json:"type"`
	Message *Message `json:"message,omitempty"`
	Chat    *Chat    `json:"chat,omitempty"`
	Data    any      `json:"data,omitempty"`
}

type Hub struct {
	mu    sync.RWMutex
	conns map[int64]map[chan Event]struct{}
}

func NewHub() *Hub { return &Hub{conns: map[int64]map[chan Event]struct{}{}} }

func (h *Hub) Subscribe(userID int64) chan Event {
	ch := make(chan Event, 64)
	h.mu.Lock()
	if h.conns[userID] == nil {
		h.conns[userID] = map[chan Event]struct{}{}
	}
	h.conns[userID][ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

func (h *Hub) Unsubscribe(userID int64, ch chan Event) {
	h.mu.Lock()
	delete(h.conns[userID], ch)
	if len(h.conns[userID]) == 0 {
		delete(h.conns, userID)
	}
	h.mu.Unlock()
}

func (h *Hub) Broadcast(users []int64, e Event) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, u := range users {
		for ch := range h.conns[u] {
			select {
			case ch <- e:
			default: // slow client: drop; it re-reads history on reconnect
			}
		}
	}
}

func (h *Hub) Online() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.conns)
}
