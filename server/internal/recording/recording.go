// Package recording: recording notice and verbatim transcript (technical trial only;
// the rules for recording are not approved yet and are NOT implemented here).
package recording

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"portal/internal/audit"
	"portal/internal/chat"
)

// Transcriber turns an audio file into text. Swappable (faster-whisper now, anything later).
type Transcriber interface {
	Transcribe(ctx context.Context, audioPath, language string) (string, error)
}

// CommandTranscriber runs an external program: <cmd...> <audioPath> <language>; text on stdout.
type CommandTranscriber struct{ Cmd []string }

func (c CommandTranscriber) Transcribe(ctx context.Context, audioPath, language string) (string, error) {
	if len(c.Cmd) == 0 {
		return "", errors.New("transcriber not configured")
	}
	args := append(append([]string{}, c.Cmd[1:]...), audioPath, language)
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

type Service struct {
	mem   chat.Membership
	post  chat.Poster
	hub   *chat.Hub
	tr    Transcriber
	files FilePaths
	audit audit.Journal
}

func New(mem chat.Membership, post chat.Poster, hub *chat.Hub, tr Transcriber, files FilePaths, j audit.Journal) *Service {
	return &Service{mem, post, hub, tr, files, j}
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
