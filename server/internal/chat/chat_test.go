package chat

import (
	"path/filepath"
	"testing"

	"portal/internal/audit"
	"portal/internal/store"
)

func TestMembershipEnforced(t *testing.T) {
	db, _ := store.Open(filepath.Join(t.TempDir(), "t.db"))
	db.Exec(`CREATE TABLE users(id INTEGER PRIMARY KEY, disabled INTEGER DEFAULT 0); INSERT INTO users(id) VALUES(1),(2),(3);`)
	j, _ := audit.New(db)
	s, err := New(db, j)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Create(1, "Team", "group", []int64{2})
	if err != nil {
		t.Fatal(err)
	}
	ch := s.Hub().Subscribe(2)
	if _, err := s.Send(1, c.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	if e := <-ch; e.Type != "chat" && e.Type != "message" {
		t.Fatal("no live event")
	}
	if _, err := s.Send(3, c.ID, "intruder"); err != ErrForbidden {
		t.Fatal("outsider could write")
	}
	if _, err := s.History(3, c.ID, 0, 10); err != ErrForbidden {
		t.Fatal("outsider could read")
	}
	if _, err := s.Create(1, "x", "direct", []int64{2, 3}); err == nil {
		t.Fatal("direct chat with 3 people accepted")
	}
	if _, err := s.Create(1, "x", "group", []int64{99}); err == nil {
		t.Fatal("unknown member accepted")
	}
}
