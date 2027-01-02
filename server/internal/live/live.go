// Package live: live translation in calls. While it is on, each participant's browser sends short
// pieces of their own speech; the server turns them into text, translates the text into the language
// of every chat member and sends subtitles to everyone. After the call each member can download the
// protocol in their own language.
package live

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"sync"
	"time"

	"portal/internal/audit"
	"portal/internal/chat"
)

var (
	ErrNotActive = errors.New("not_active")
	ErrBusy      = errors.New("busy")
)

// Speech is the speech service (speechd.py). Swappable.
type Speech interface {
	Transcribe(ctx context.Context, pcm []byte) (lang, text string, err error)
	Translate(ctx context.Context, text, source string, targets []string) (map[string]string, error)
}

// People gives names and languages (from the accounts module).
type People interface {
	NameOf(userID int64) string
	LanguageOf(userID int64) string
}

type Caption struct {
	ChatID       int64             `json:"chatId"`
	Session      string            `json:"session"`
	At           int64             `json:"at"`
	SpeakerID    int64             `json:"speakerId"`
	Speaker      string            `json:"speaker"`
	Source       string            `json:"source"`
	Text         string            `json:"text"`
	Translations map[string]string `json:"translations"`
}

type chunk struct {
	speaker int64
	at      int64
	pcm     []byte
}

type session struct {
	id      string
	by      int64
	queue   chan chunk
	stopped chan struct{}
}

type Service struct {
	db     *sql.DB
	mem    chat.Membership
	post   chat.Poster
	hub    *chat.Hub
	people People
	speech Speech
	audit  audit.Journal
	mu     sync.Mutex
	active map[int64]*session // chat -> running session
}

func New(db *sql.DB, mem chat.Membership, post chat.Poster, hub *chat.Hub, people People, speech Speech, j audit.Journal) (*Service, error) {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS live_captions(id INTEGER PRIMARY KEY, chat_id INTEGER NOT NULL, session TEXT NOT NULL,
		at INTEGER NOT NULL, speaker_id INTEGER NOT NULL, source_lang TEXT NOT NULL, text TEXT NOT NULL, translations TEXT NOT NULL);
		CREATE INDEX IF NOT EXISTS live_captions_session ON live_captions(chat_id, session, at);`)
	return &Service{db: db, mem: mem, post: post, hub: hub, people: people, speech: speech, audit: j, active: map[int64]*session{}}, err
}

// State turns live translation on or off for a chat's call. Everyone is told (banner), like recording.
func (s *Service) State(userID, chatID int64, on bool) (string, error) {
	if !s.mem.IsMember(chatID, userID) {
		s.audit.Log(userID, "live.state", "", "refused_not_member", "")
		return "", chat.ErrForbidden
	}
	s.mu.Lock()
	cur := s.active[chatID]
	if on {
		if cur != nil {
			s.mu.Unlock()
			return cur.id, nil
		}
		raw := make([]byte, 8)
		_, _ = rand.Read(raw)
		ss := &session{id: hex.EncodeToString(raw), by: userID, queue: make(chan chunk, 64), stopped: make(chan struct{})}
		s.active[chatID] = ss
		s.mu.Unlock()
		go s.worker(chatID, ss)
		s.audit.Log(userID, "live.on", ss.id, "ok", "")
		s.hub.Broadcast(s.mem.Members(chatID), chat.Event{Type: "live", Data: map[string]any{"chatId": chatID, "state": "on", "session": ss.id, "by": userID}})
		return ss.id, nil
	}
	if cur == nil {
		s.mu.Unlock()
		return "", nil
	}
	delete(s.active, chatID)
	s.mu.Unlock()
	close(cur.queue) // the worker finishes what is queued, then posts the protocol message
	s.audit.Log(userID, "live.off", cur.id, "ok", "")
	s.hub.Broadcast(s.mem.Members(chatID), chat.Event{Type: "live", Data: map[string]any{"chatId": chatID, "state": "off", "session": cur.id, "by": userID}})
	return cur.id, nil
}

// Active tells a client that joins a call whether translation is already running.
func (s *Service) Active(userID, chatID int64) (string, bool) {
	if !s.mem.IsMember(chatID, userID) {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ss := s.active[chatID]; ss != nil {
		return ss.id, true
	}
	return "", false
}

// Chunk accepts a piece of the caller's OWN speech (the speaker is always the logged-in user).
func (s *Service) Chunk(userID, chatID int64, pcm []byte) error {
	if !s.mem.IsMember(chatID, userID) {
		return chat.ErrForbidden
	}
	s.mu.Lock()
	ss := s.active[chatID]
	s.mu.Unlock()
	if ss == nil {
		return ErrNotActive
	}
	select {
	case ss.queue <- chunk{userID, time.Now().UnixMilli() - int64(len(pcm)/32), pcm}: // 16 kHz * 2 bytes = 32 bytes per ms
		return nil
	default:
		return ErrBusy // the speech service cannot keep up; the browser drops this piece
	}
}

func (s *Service) worker(chatID int64, ss *session) {
	for c := range ss.queue {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		s.process(ctx, chatID, ss.id, c)
		cancel()
	}
	// session ended: tell the chat that the protocol can be downloaded (if anything was said)
	var n int
	s.db.QueryRow(`SELECT count(*) FROM live_captions WHERE chat_id=? AND session=?`, chatID, ss.id).Scan(&n)
	if n > 0 {
		_, _ = s.post.Post(chat.Message{ChatID: chatID, SenderID: ss.by, Kind: "system", Text: "live_protocol:" + ss.id})
	}
	close(ss.stopped)
}

func (s *Service) process(ctx context.Context, chatID int64, sessionID string, c chunk) {
	src, text, err := s.speech.Transcribe(ctx, c.pcm)
	if err != nil {
		log.Printf("live: speech failed: %v", err)
		return
	}
	if text == "" {
		return
	}
	targets := map[string]bool{}
	members := s.mem.Members(chatID)
	for _, m := range members {
		targets[s.people.LanguageOf(m)] = true
	}
	var list []string
	for l := range targets {
		list = append(list, l)
	}
	sort.Strings(list)
	tr, err := s.speech.Translate(ctx, text, src, list)
	if err != nil {
		log.Printf("live: translation failed: %v", err)
		tr = map[string]string{}
	}
	tr[src] = text
	cap := Caption{ChatID: chatID, Session: sessionID, At: c.at, SpeakerID: c.speaker, Speaker: s.people.NameOf(c.speaker), Source: src, Text: text, Translations: tr}
	b, _ := json.Marshal(tr)
	_, _ = s.db.Exec(`INSERT INTO live_captions(chat_id,session,at,speaker_id,source_lang,text,translations) VALUES(?,?,?,?,?,?,?)`,
		chatID, sessionID, c.at, c.speaker, src, text, string(b))
	s.hub.Broadcast(members, chat.Event{Type: "caption", Data: cap})
}

// Protocol returns the meeting's captions in one language, in time order (members only).
func (s *Service) Protocol(userID, chatID int64, sessionID, lang string) ([]Caption, error) {
	if !s.mem.IsMember(chatID, userID) {
		s.audit.Log(userID, "live.protocol", sessionID, "refused_not_member", "")
		return nil, chat.ErrForbidden
	}
	rows, err := s.db.Query(`SELECT at,speaker_id,source_lang,text,translations FROM live_captions WHERE chat_id=? AND session=? ORDER BY at`, chatID, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Caption
	for rows.Next() {
		var c Caption
		var tj string
		if err := rows.Scan(&c.At, &c.SpeakerID, &c.Source, &c.Text, &tj); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(tj), &c.Translations)
		if t, ok := c.Translations[lang]; ok && t != "" {
			c.Text = t
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close() // the database has one connection: free it before asking for names
	for i := range out {
		out[i].Speaker = s.people.NameOf(out[i].SpeakerID)
	}
	s.audit.Log(userID, "live.protocol", sessionID, "ok", "")
	return out, nil
}

// ---- HTTP client for speechd ----

type HTTPSpeech struct {
	URL, Token string
	Client     *http.Client
}

func (h HTTPSpeech) do(ctx context.Context, path, ctype string, body []byte, out any) error {
	if h.URL == "" {
		return errors.New("speech service not configured")
	}
	req, _ := http.NewRequestWithContext(ctx, "POST", h.URL+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", ctype)
	req.Header.Set("X-Portal-Token", h.Token)
	c := h.Client
	if c == nil {
		c = http.DefaultClient
	}
	r, err := c.Do(req)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if r.StatusCode != 200 {
		return fmt.Errorf("speechd %s: %d %s", path, r.StatusCode, b)
	}
	return json.Unmarshal(b, out)
}

func (h HTTPSpeech) Transcribe(ctx context.Context, pcm []byte) (string, string, error) {
	var out struct{ Lang, Text string }
	err := h.do(ctx, "/transcribe?lang=auto", "application/octet-stream", pcm, &out)
	return out.Lang, out.Text, err
}

func (h HTTPSpeech) Translate(ctx context.Context, text, source string, targets []string) (map[string]string, error) {
	b, _ := json.Marshal(map[string]any{"text": text, "source": source, "targets": targets})
	out := map[string]string{}
	err := h.do(ctx, "/translate", "application/json", b, &out)
	return out, err
}
