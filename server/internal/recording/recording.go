// Package recording: recording notice and verbatim transcript (technical trial only;
// the rules for recording are not approved yet and are NOT implemented here).
package recording

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"portal/internal/audit"
	"portal/internal/chat"
)

// Transcriber turns an audio file into text. Swappable (faster-whisper now, anything later).
type Transcriber interface {
	Transcribe(ctx context.Context, audioPath, language string) (string, error)
	Segments(ctx context.Context, audioPath, language string) ([]Segment, error)
}

// Segment is a piece of speech with its time from the start of the file (seconds).
type Segment struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
}

// CommandTranscriber runs an external program: <cmd...> <audioPath> <language>; text on stdout.
type CommandTranscriber struct{ Cmd []string }

func (c CommandTranscriber) Transcribe(ctx context.Context, audioPath, language string) (string, error) {
	return c.run(ctx, audioPath, language)
}

func (c CommandTranscriber) Segments(ctx context.Context, audioPath, language string) ([]Segment, error) {
	out, err := c.run(ctx, audioPath, language, "--segments")
	if err != nil {
		return nil, err
	}
	var segs []Segment
	if err := json.Unmarshal([]byte(out), &segs); err != nil {
		return nil, fmt.Errorf("transcriber output: %w", err)
	}
	return segs, nil
}

func (c CommandTranscriber) run(ctx context.Context, audioPath, language string, extra ...string) (string, error) {
	if len(c.Cmd) == 0 {
		return "", errors.New("transcriber not configured")
	}
	args := append(append(append([]string{}, c.Cmd[1:]...), audioPath, language), extra...)
	prog := c.Cmd[0]
	if _, err := os.Stat(prog); err == nil { // a file next to the server: use its full path (Go refuses "current folder" lookups)
		if abs, err := filepath.Abs(prog); err == nil {
			prog = abs
		}
	}
	cmd := exec.CommandContext(ctx, prog, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		tail := stderr.String()
		if len(tail) > 2000 {
			tail = tail[len(tail)-2000:]
		}
		err = fmt.Errorf("%w: %s", err, tail)
	}
	return strings.TrimSpace(string(out)), err
}

type FilePaths interface {
	PathFor(fileID int64) (string, error)
}

// Names gives a person's display name (the server decides names, never the browser).
type Names interface{ NameOf(userID int64) string }

type Service struct {
	mem   chat.Membership
	post  chat.Poster
	hub   *chat.Hub
	tr    Transcriber
	files FilePaths
	audit audit.Journal
	names Names
	mu    sync.Mutex
	owner map[int64]int64 // chat -> user who is recording now (one recording per call)
}

var ErrAlreadyRecording = errors.New("already_recording")

func New(mem chat.Membership, post chat.Poster, hub *chat.Hub, tr Transcriber, files FilePaths, names Names, j audit.Journal) *Service {
	return &Service{mem: mem, post: post, hub: hub, tr: tr, files: files, names: names, audit: j, owner: map[int64]int64{}}
}

// Notify tells every chat member that recording started or stopped (shown as banner + system message).
func (s *Service) Notify(userID, chatID int64, state string) error {
	if state != "started" && state != "stopped" {
		return errors.New("bad state")
	}
	if !s.mem.IsMember(chatID, userID) {
		s.audit.Log(userID, "recording."+state, "", "refused_not_member", "")
		return chat.ErrForbidden
	}
	s.mu.Lock()
	cur, busy := s.owner[chatID]
	switch {
	case state == "started" && busy && cur != userID:
		s.mu.Unlock()
		return ErrAlreadyRecording
	case state == "started":
		s.owner[chatID] = userID
	case state == "stopped" && busy && cur != userID:
		s.mu.Unlock()
		return ErrAlreadyRecording
	default:
		delete(s.owner, chatID)
	}
	s.mu.Unlock()
	s.audit.Log(userID, "recording."+state, "", "ok", "")
	s.hub.Broadcast(s.mem.Members(chatID), chat.Event{Type: "recording", Data: map[string]any{"chatId": chatID, "state": state, "by": userID}})
	_, err := s.post.Post(chat.Message{ChatID: chatID, SenderID: userID, Kind: "system", Text: "recording_" + state})
	return err
}

// TranscribeFile runs in background and posts the verbatim text into the chat.
func (s *Service) TranscribeFile(userID, chatID, fileID int64, language string) error {
	if !s.mem.IsMember(chatID, userID) {
		return chat.ErrForbidden
	}
	path, err := s.files.PathFor(fileID)
	if err != nil {
		return err
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		text, err := s.tr.Transcribe(ctx, path, language)
		msg := "transcript:" + text
		if err != nil || text == "" {
			log.Printf("transcription failed (file %d): %v", fileID, err) // shown in the «Портал» window
			msg = "transcript_failed"
		}
		_, _ = s.post.Post(chat.Message{ChatID: chatID, SenderID: userID, Kind: "system", Text: msg})
	}()
	return nil
}

// Track is one participant's separate recording of the call.
type Track struct {
	FileID   int64 `json:"fileId"`
	UserID   int64 `json:"userId"`   // whose voice it is (from the call identity)
	OffsetMs int64 `json:"offsetMs"` // when this track started, counted from the start of the recording
}

// TranscribeCall transcribes each participant separately and merges the text by time:
// "Anna Keller: ...", "Ben Fischer: ...". Exactly who said what, no guessing by voice.
func (s *Service) TranscribeCall(userID, chatID int64, tracks []Track, language string) error {
	if !s.mem.IsMember(chatID, userID) {
		return chat.ErrForbidden
	}
	if len(tracks) == 0 || len(tracks) > 100 {
		return errors.New("bad tracks")
	}
	type job struct {
		path, name string
		offset     float64
	}
	var jobs []job
	for _, t := range tracks {
		if !s.mem.IsMember(chatID, t.UserID) { // a voice can only belong to a member of this chat
			return chat.ErrForbidden
		}
		p, err := s.files.PathFor(t.FileID)
		if err != nil {
			return err
		}
		jobs = append(jobs, job{p, s.names.NameOf(t.UserID), float64(t.OffsetMs) / 1000})
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
		defer cancel()
		type line struct {
			at         float64
			name, text string
		}
		var lines []line
		for _, j := range jobs {
			segs, err := s.tr.Segments(ctx, j.path, language)
			if err != nil {
				log.Printf("transcription failed (%s): %v", j.name, err)
				continue
			}
			for _, sg := range segs {
				if strings.TrimSpace(sg.Text) != "" {
					lines = append(lines, line{j.offset + sg.Start, j.name, sg.Text})
				}
			}
		}
		sort.SliceStable(lines, func(a, b int) bool { return lines[a].at < lines[b].at })
		var b strings.Builder
		for i, l := range lines {
			// merge consecutive pieces of the same speaker into one line
			if i > 0 && lines[i-1].name == l.name {
				b.WriteString(" " + l.text)
				continue
			}
			if i > 0 {
				b.WriteString("\n")
			}
			b.WriteString(l.name + ": " + l.text)
		}
		msg := "transcript:" + b.String()
		if b.Len() == 0 {
			msg = "transcript_failed"
		}
		_, _ = s.post.Post(chat.Message{ChatID: chatID, SenderID: userID, Kind: "system", Text: msg})
	}()
	return nil
}
