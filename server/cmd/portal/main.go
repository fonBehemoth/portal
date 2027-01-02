// Портал (working name) — trial server. One program for Windows and Linux.
//
//	portal serve   -data ./data -web ../web -addr :8080
//	portal adduser -data ./data -login anna -name "Anna Keller" [-admin]   (password is asked or read from PORTAL_PASSWORD)
package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"portal/internal/audit"
	"portal/internal/auth"
	"portal/internal/calls"
	"portal/internal/chat"
	"portal/internal/files"
	"portal/internal/httpx"
	"portal/internal/live"
	"portal/internal/recording"
	"portal/internal/store"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("usage: portal serve|adduser [flags]")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "serve":
		serve(os.Args[2:])
	case "adduser":
		adduser(os.Args[2:])
	default:
		fmt.Println("usage: portal serve|adduser [flags]")
		os.Exit(2)
	}
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// secret reads a secret from env, or from a file in the data folder (created once, random).
// Secrets never live in the code.
func secret(dataDir, envName, file string) string {
	if v := os.Getenv(envName); v != "" {
		return v
	}
	p := filepath.Join(dataDir, file)
	if b, err := os.ReadFile(p); err == nil {
		return strings.TrimSpace(string(b))
	}
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	s := hex.EncodeToString(raw)
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		log.Fatal(err)
	}
	return s
}

type services struct {
	audit *audit.SQLJournal
	auth  *auth.Service
	chat  *chat.Service
}

func open(dataDir string) services {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		log.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dataDir, "portal.db"))
	if err != nil {
		log.Fatal(err)
	}
	j, err := audit.New(db)
	must(err)
	a, err := auth.New(db, j)
	must(err)
	c, err := chat.New(db, j)
	must(err)
	return services{j, a, c}
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func serve(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	dataDir := fs.String("data", env("PORTAL_DATA", "data"), "data folder")
	webDir := fs.String("web", env("PORTAL_WEB", "web"), "web client folder")
	addr := fs.String("addr", env("PORTAL_ADDR", ":8080"), "listen address")
	cert := fs.String("cert", env("PORTAL_TLS_CERT", ""), "TLS certificate (needed for camera/mic outside localhost)")
	key := fs.String("key", env("PORTAL_TLS_KEY", ""), "TLS key")
	lkURL := fs.String("livekit-url", env("LIVEKIT_URL", "ws://localhost:7880"), "LiveKit address as seen by browsers")
	lkKey := fs.String("livekit-key", env("LIVEKIT_API_KEY", "portal"), "LiveKit API key")
	origins := fs.String("origins", env("PORTAL_ORIGINS", ""), "extra allowed WebSocket origins, comma separated")
	transcriber := fs.String("transcriber", env("PORTAL_TRANSCRIBER", ""), "transcription command, e.g. \"python transcribe.py\"")
	speechURL := fs.String("speech", env("PORTAL_SPEECH_URL", ""), "speech service for live translation, e.g. http://127.0.0.1:8791")
	rate := fs.Float64("rate", 20, "requests per second per IP")
	fs.Parse(args)

	s := open(*dataDir)
	lkSecret := secret(*dataDir, "LIVEKIT_API_SECRET", "livekit.secret")
	f, err := files.New(s.chat.DB(), filepath.Join(*dataDir, "files"), s.chat, s.audit)
	must(err)
	cl := calls.New(*lkKey, lkSecret, *lkURL, s.chat, s.audit)
	rec := recording.New(s.chat, s.chat, s.chat.Hub(), recording.CommandTranscriber{Cmd: strings.Fields(*transcriber)}, f, s.auth, s.audit)
	lv, err := live.New(s.chat.DB(), s.chat, s.chat, s.chat.Hub(), s.auth,
		live.HTTPSpeech{URL: *speechURL, Token: secret(*dataDir, "PORTAL_SPEECHD_TOKEN", "speechd.secret"), Client: &http.Client{Timeout: 90 * time.Second}}, s.audit)
	must(err)
	api := &httpx.API{Auth: s.auth, Chat: s.chat, Files: f, Calls: cl, Recording: rec, Live: lv, Audit: s.audit}
	if *origins != "" {
		api.Origins = strings.Split(*origins, ",")
	}
	api.SetRateLimit(*rate, *rate*5)

	srv := &http.Server{
		Addr:              *addr,
		Handler:           api.Routes(http.FileServer(http.Dir(*webDir))),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	log.Printf("Портал: %s (LiveKit %s)", *addr, *lkURL)
	if *cert != "" {
		log.Fatal(srv.ListenAndServeTLS(*cert, *key))
	}
	log.Fatal(srv.ListenAndServe())
}

func adduser(args []string) {
	fs := flag.NewFlagSet("adduser", flag.ExitOnError)
	dataDir := fs.String("data", env("PORTAL_DATA", "data"), "data folder")
	login := fs.String("login", "", "login")
	name := fs.String("name", "", "full name")
	lang := fs.String("lang", "en", "en|de|uk|ru")
	admin := fs.Bool("admin", false, "administrator")
	fs.Parse(args)
	pw := os.Getenv("PORTAL_PASSWORD")
	if pw == "" {
		fmt.Print("Password (min 10 chars): ")
		pw, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		pw = strings.TrimSpace(pw)
	}
	s := open(*dataDir)
	id, err := s.auth.CreateUser(*login, *name, pw, *admin, *lang)
	must(err)
	fmt.Printf("user %d created\n", id)
}
