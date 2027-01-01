package auth

import (
	"context"
	"path/filepath"
	"testing"

	"portal/internal/audit"
	"portal/internal/store"
)

func newSvc(t *testing.T) *Service {
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	j, _ := audit.New(db)
	s, err := New(db, j)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLoginAndLockout(t *testing.T) {
	s := newSvc(t)
	if _, err := s.CreateUser("anna", "Anna Keller", "short", false, "en"); err == nil {
		t.Fatal("short password accepted")
	}
	if _, err := s.CreateUser("anna", "Anna Keller", "correct-horse-1", false, "en"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tok, _, err := s.Login(ctx, "ANNA ", "correct-horse-1", "1.1.1.1")
	if err != nil {
		t.Fatal(err)
	}
	if u, err := s.UserBySession(tok); err != nil || u.Login != "anna" {
		t.Fatal("session not valid")
	}
	for i := 0; i < maxFailures; i++ {
		s.Login(ctx, "anna", "wrong", "2.2.2.2")
	}
	if _, _, err := s.Login(ctx, "anna", "correct-horse-1", "3.3.3.3"); err != ErrLocked {
		t.Fatalf("want locked after %d failures, got %v", maxFailures, err)
	}
	s.RevokeAll(1)
	if _, err := s.UserBySession(tok); err == nil {
		t.Fatal("revoked session still valid")
	}
	if _, err := s.UserBySession("forged"); err == nil {
		t.Fatal("forged token accepted")
	}
}
