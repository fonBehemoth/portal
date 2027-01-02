// Package httpx is the HTTP/WebSocket interface. It only translates requests into
// calls to module interfaces; no business logic lives here.
package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"portal/internal/audit"
	"portal/internal/auth"
	"portal/internal/calls"
	"portal/internal/chat"
	"portal/internal/docx"
	"portal/internal/files"
	"portal/internal/live"
	"portal/internal/recording"
)

type API struct {
	Auth      *auth.Service
	Chat      *chat.Service
	Files     *files.Service
	Calls     *calls.Service
	Recording *recording.Service
	Live      *live.Service
	Audit     audit.Journal
	Origins   []string // allowed WebSocket origins; empty = same host only
	rl        rateLimiter
}

func (a *API) Routes(static http.Handler) http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("POST /api/login", a.login)
	m.HandleFunc("POST /api/logout", a.authed(a.logout))
	m.HandleFunc("GET /api/me", a.authed(a.me))
	m.HandleFunc("PUT /api/me/language", a.authed(a.setLang))
	m.HandleFunc("GET /api/users", a.authed(a.users))
	m.HandleFunc("GET /api/chats", a.authed(a.chats))
	m.HandleFunc("POST /api/chats", a.authed(a.createChat))
	m.HandleFunc("GET /api/chats/{id}/messages", a.authed(a.history))
	m.HandleFunc("POST /api/chats/{id}/messages", a.authed(a.send))
	m.HandleFunc("POST /api/chats/{id}/files", a.authed(a.upload))
	m.HandleFunc("GET /api/files/{id}", a.authed(a.download))
	m.HandleFunc("POST /api/chats/{id}/call-token", a.authed(a.callToken))
	m.HandleFunc("POST /api/chats/{id}/recording", a.authed(a.recordingNotice))
	m.HandleFunc("POST /api/chats/{id}/transcribe/{file}", a.authed(a.transcribe))
	m.HandleFunc("POST /api/chats/{id}/transcribe-call", a.authed(a.transcribeCall))
	m.HandleFunc("GET /api/messages/{id}/transcript.docx", a.authed(a.transcriptDocx))
	m.HandleFunc("GET /api/chats/{id}/live", a.authed(a.liveGet))
	m.HandleFunc("POST /api/chats/{id}/live", a.authed(a.liveSet))
	m.HandleFunc("POST /api/chats/{id}/live/audio", a.authed(a.liveAudio))
	m.HandleFunc("GET /api/chats/{id}/live/{session}/protocol.docx", a.authed(a.liveProtocol))
	m.HandleFunc("GET /api/search", a.authed(a.search))
	m.HandleFunc("GET /api/ws", a.ws)
	m.Handle("/", static)
	return a.secure(m)
}

// ---- middleware ----

func clientIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func (a *API) secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(self), microphone=(self), geolocation=()")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self'; img-src 'self' blob: data:; media-src 'self' blob:; connect-src 'self' ws: wss:; worker-src 'self' blob:; frame-ancestors 'none'")
		if r.TLS != nil {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		if !a.rl.allow(clientIP(r)) {
			a.Audit.Log(0, "http", r.URL.Path, "refused_rate_limit", clientIP(r))
			http.Error(w, "too many requests", http.StatusTooManyRequests)
			return
		}
		if r.ContentLength > files.MaxSize+1<<20 {
			http.Error(w, "too large", http.StatusRequestEntityTooLarge)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type authedFn func(w http.ResponseWriter, r *http.Request, u auth.User)

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		return h[7:]
	}
	return ""
}

func (a *API) authed(fn authedFn) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, err := a.Auth.UserBySession(bearer(r))
		if err != nil {
			a.Audit.Log(0, "http", r.URL.Path, "refused_no_session", clientIP(r))
			writeErr(w, http.StatusUnauthorized, "no_session")
			return
		}
		fn(w, r, u)
	}
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, v any) {
	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Slice && rv.IsNil() {
		v = []any{} // empty list is sent as [] (not null), clients can always loop over it
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func fail(w http.ResponseWriter, err error) {
	if errors.Is(err, recording.ErrAlreadyRecording) {
		writeErr(w, http.StatusConflict, "already_recording")
		return
	}
	if errors.Is(err, live.ErrNotActive) {
		writeErr(w, http.StatusConflict, "live_off")
		return
	}
	if errors.Is(err, live.ErrBusy) {
		writeErr(w, http.StatusTooManyRequests, "busy")
		return
	}
	if errors.Is(err, chat.ErrForbidden) {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	writeErr(w, http.StatusBadRequest, "bad_request")
}

func readJSON(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(v)
}

func pathID(r *http.Request, name string) int64 {
	v, _ := strconv.ParseInt(r.PathValue(name), 10, 64)
	return v
}

// ---- handlers ----

func (a *API) login(w http.ResponseWriter, r *http.Request) {
	var in struct{ Login, Password string }
	if readJSON(r, &in) != nil || len(in.Password) > 200 {
		writeErr(w, 400, "bad_request")
		return
	}
	tok, u, err := a.Auth.Login(r.Context(), in.Login, in.Password, clientIP(r))
	switch {
	case errors.Is(err, auth.ErrLocked):
		writeErr(w, http.StatusTooManyRequests, "locked")
	case err != nil:
		writeErr(w, http.StatusUnauthorized, "bad_credentials")
	default:
		writeJSON(w, map[string]any{"token": tok, "user": u})
	}
}

func (a *API) logout(w http.ResponseWriter, r *http.Request, u auth.User) {
	a.Auth.Logout(bearer(r))
	writeJSON(w, map[string]bool{"ok": true})
}

func (a *API) me(w http.ResponseWriter, r *http.Request, u auth.User) { writeJSON(w, u) }

var langs = map[string]bool{"en": true, "de": true, "uk": true, "ru": true}

func (a *API) setLang(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in struct{ Language string }
	if readJSON(r, &in) != nil || !langs[in.Language] {
		writeErr(w, 400, "bad_request")
		return
	}
	_ = a.Auth.SetLanguage(u.ID, in.Language)
	writeJSON(w, map[string]bool{"ok": true})
}

func (a *API) users(w http.ResponseWriter, r *http.Request, u auth.User) {
	list, err := a.Auth.ListUsers()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, list)
}

func (a *API) chats(w http.ResponseWriter, r *http.Request, u auth.User) {
	list, err := a.Chat.ListFor(u.ID)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, list)
}

func (a *API) createChat(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in struct {
		Title   string
		Kind    string
		Members []int64
	}
	if readJSON(r, &in) != nil || len(in.Members) > 500 {
		writeErr(w, 400, "bad_request")
		return
	}
	c, err := a.Chat.Create(u.ID, in.Title, in.Kind, in.Members)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, c)
}

func (a *API) history(w http.ResponseWriter, r *http.Request, u auth.User) {
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	list, err := a.Chat.History(u.ID, pathID(r, "id"), before, 50)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, list)
}

func (a *API) send(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in struct{ Text string }
	if readJSON(r, &in) != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	m, err := a.Chat.Send(u.ID, pathID(r, "id"), in.Text)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, m)
}

func (a *API) upload(w http.ResponseWriter, r *http.Request, u auth.User) {
	chatID := pathID(r, "id")
	r.Body = http.MaxBytesReader(w, r.Body, files.MaxSize+1<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	part, err := mr.NextPart()
	if err != nil || part.FormName() != "file" {
		writeErr(w, 400, "bad_request")
		return
	}
	fl, err := a.Files.Save(u.ID, chatID, part.FileName(), part.Header.Get("Content-Type"), part)
	if err != nil {
		fail(w, err)
		return
	}
	kind := r.URL.Query().Get("kind") // "recording" uploads are not shown as a file message
	if kind == "recording" {
		writeJSON(w, map[string]any{"fileId": fl.ID})
		return
	}
	m, err := a.Chat.Post(chat.Message{ChatID: chatID, SenderID: u.ID, Kind: "file", Text: "", FileID: fl.ID, FileName: fl.Name})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, m)
}

func (a *API) download(w http.ResponseWriter, r *http.Request, u auth.User) {
	fl, f, err := a.Files.Open(u.ID, pathID(r, "id"))
	if err != nil {
		fail(w, err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", fl.Mime)
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+urlEscape(fl.Name))
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, "", time.Time{}, f)
}

func (a *API) callToken(w http.ResponseWriter, r *http.Request, u auth.User) {
	tok, err := a.Calls.Token(u.ID, u.Name, pathID(r, "id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, map[string]string{"token": tok, "url": a.Calls.URL()})
}

func (a *API) recordingNotice(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in struct{ State string }
	if readJSON(r, &in) != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	if err := a.Recording.Notify(u.ID, pathID(r, "id"), in.State); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (a *API) transcribe(w http.ResponseWriter, r *http.Request, u auth.User) {
	lang := r.URL.Query().Get("lang") // en|de|uk|ru, anything else = detect from the sound
	if !langs[lang] {
		lang = "auto"
	}
	if err := a.Recording.TranscribeFile(u.ID, pathID(r, "id"), pathID(r, "file"), lang); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// ws: the browser connects, then must send {"token": "..."} within 5 seconds.
// The token is never put in the URL (URLs end up in logs).
func (a *API) ws(w http.ResponseWriter, r *http.Request) {
	opts := &websocket.AcceptOptions{OriginPatterns: a.Origins}
	c, err := websocket.Accept(w, r, opts)
	if err != nil {
		a.Audit.Log(0, "ws", "", "refused_origin", clientIP(r))
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(4 << 10)
	ctx := r.Context()
	rctx, cancel := contextWithTimeout(ctx, 5*time.Second)
	_, data, err := c.Read(rctx)
	cancel()
	var hello struct{ Token string }
	if err != nil || json.Unmarshal(data, &hello) != nil {
		c.Close(websocket.StatusPolicyViolation, "auth")
		return
	}
	u, err := a.Auth.UserBySession(hello.Token)
	if err != nil {
		a.Audit.Log(0, "ws", "", "refused_no_session", clientIP(r))
		c.Close(websocket.StatusPolicyViolation, "auth")
		return
	}
	ch := a.Chat.Hub().Subscribe(u.ID)
	defer a.Chat.Hub().Unsubscribe(u.ID, ch)
	go func() { // reader: keeps the connection alive, ignores input
		for {
			if _, _, err := c.Read(ctx); err != nil {
				c.CloseNow()
				return
			}
		}
	}()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	recheck := time.NewTicker(time.Minute) // a revoked session is cut within a minute
	defer recheck.Stop()
	for {
		select {
		case e := <-ch:
			b, _ := json.Marshal(e)
			wctx, cancel := contextWithTimeout(ctx, 10*time.Second)
			err := c.Write(wctx, websocket.MessageText, b)
			cancel()
			if err != nil {
				return
			}
		case <-ping.C:
			pctx, cancel := contextWithTimeout(ctx, 10*time.Second)
			err := c.Ping(pctx)
			cancel()
			if err != nil {
				return
			}
		case <-recheck.C:
			if _, err := a.Auth.UserBySession(hello.Token); err != nil {
				c.Close(websocket.StatusPolicyViolation, "session ended")
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

// ---- simple per-IP rate limiter (token bucket) ----

type bucket struct {
	tokens float64
	last   time.Time
}

type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	Rate    float64 // tokens per second
	Burst   float64
}

func (l *rateLimiter) allow(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buckets == nil {
		l.buckets = map[string]*bucket{}
		if l.Rate == 0 {
			l.Rate, l.Burst = 20, 100
		}
	}
	now := time.Now()
	b := l.buckets[ip]
	if b == nil {
		b = &bucket{tokens: l.Burst, last: now}
		l.buckets[ip] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * l.Rate
	if b.tokens > l.Burst {
		b.tokens = l.Burst
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func (a *API) SetRateLimit(rate, burst float64) { a.rl.Rate, a.rl.Burst = rate, burst }

// transcriptDocx gives a call transcript as a Word file (only to members of the chat).
func (a *API) transcriptDocx(w http.ResponseWriter, r *http.Request, u auth.User) {
	m, title, err := a.Chat.Get(u.ID, pathID(r, "id"))
	if err != nil {
		fail(w, err)
		return
	}
	if m.Kind != "system" || !strings.HasPrefix(m.Text, "transcript:") {
		writeErr(w, 400, "bad_request")
		return
	}
	when := time.UnixMilli(m.CreatedAt).Format("2006-01-02 15:04")
	name := "transcript-" + time.UnixMilli(m.CreatedAt).Format("2006-01-02-1504") + ".docx"
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.wordprocessingml.document")
	w.Header().Set("Content-Disposition", "attachment; filename="+name)
	w.Header().Set("Cache-Control", "private, no-store")
	a.Audit.Log(u.ID, "transcript.download", strconv.FormatInt(m.ID, 10), "ok", clientIP(r))
	_ = docx.Write(w, title, []string{when}, strings.TrimPrefix(m.Text, "transcript:"))
}

func (a *API) search(w http.ResponseWriter, r *http.Request, u auth.User) {
	hits, err := a.Chat.Search(u.ID, r.URL.Query().Get("q"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, hits)
}

func (a *API) transcribeCall(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in struct {
		Language string
		Tracks   []recording.Track
	}
	if readJSON(r, &in) != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	if !langs[in.Language] {
		in.Language = "auto"
	}
	if err := a.Recording.TranscribeCall(u.ID, pathID(r, "id"), in.Tracks, in.Language); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// ---- live translation ----

func (a *API) liveGet(w http.ResponseWriter, r *http.Request, u auth.User) {
	id, on := a.Live.Active(u.ID, pathID(r, "id"))
	writeJSON(w, map[string]any{"on": on, "session": id})
}

func (a *API) liveSet(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in struct{ On bool }
	if readJSON(r, &in) != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	id, err := a.Live.State(u.ID, pathID(r, "id"), in.On)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"on": in.On, "session": id})
}

// liveAudio: body = raw PCM 16 kHz mono s16le of the caller's own microphone, at most 15 s.
func (a *API) liveAudio(w http.ResponseWriter, r *http.Request, u auth.User) {
	const max = 16000 * 2 * 15
	b, err := io.ReadAll(io.LimitReader(r.Body, max+1))
	if err != nil || len(b) == 0 || len(b) > max || len(b)%2 != 0 {
		writeErr(w, 400, "bad_request")
		return
	}
	if err := a.Live.Chunk(u.ID, pathID(r, "id"), b); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (a *API) liveProtocol(w http.ResponseWriter, r *http.Request, u auth.User) {
	sess := r.PathValue("session")
	if len(sess) != 16 {
		writeErr(w, 400, "bad_request")
		return
	}
	lang := r.URL.Query().Get("lang")
	if !langs[lang] {
		lang = u.Language
	}
	caps, err := a.Live.Protocol(u.ID, pathID(r, "id"), sess, lang)
	if err != nil {
		fail(w, err)
		return
	}
	var lines []string
	var last string
	for _, c := range caps {
		if c.Speaker == last && len(lines) > 0 {
			lines[len(lines)-1] += " " + c.Text
			continue
		}
		last = c.Speaker
		lines = append(lines, c.Speaker+": "+c.Text)
	}
	title := map[string]string{"en": "Meeting protocol", "de": "Besprechungsprotokoll", "uk": "Протокол зустрічі", "ru": "Протокол встречи"}[lang]
	note := map[string]string{"en": "Machine translation", "de": "Maschinelle Übersetzung", "uk": "Машинний переклад", "ru": "Машинный перевод"}[lang]
	when := ""
	if len(caps) > 0 {
		when = time.UnixMilli(caps[0].At).Format("2006-01-02 15:04")
	}
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.wordprocessingml.document")
	w.Header().Set("Content-Disposition", `attachment; filename="protocol-`+lang+`.docx"`)
	_ = docx.Write(w, title, []string{when, note}, strings.Join(lines, "\n"))
}
