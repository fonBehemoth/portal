// Package calls issues LiveKit access tokens. A user gets a token for a chat's
// call room only if the server confirms they are a member of that chat.
package calls

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	"portal/internal/audit"
	"portal/internal/chat"
)

type Service struct {
	apiKey, apiSecret, url string
	mem                    chat.Membership
	audit                  audit.Journal
}

func New(apiKey, apiSecret, url string, mem chat.Membership, j audit.Journal) *Service {
	return &Service{apiKey, apiSecret, url, mem, j}
}

func (s *Service) URL() string { return s.url }

func RoomName(chatID int64) string { return fmt.Sprintf("chat-%d", chatID) }

// Token returns a short-lived LiveKit JWT (HS256) for the chat's room.
func (s *Service) Token(userID int64, name string, chatID int64) (string, error) {
	if !s.mem.IsMember(chatID, userID) {
		s.audit.Log(userID, "call.join", RoomName(chatID), "refused_not_member", "")
		return "", chat.ErrForbidden
	}
	now := time.Now()
	claims := map[string]any{
		"iss": s.apiKey, "sub": fmt.Sprintf("u%d", userID), "name": name,
		"nbf": now.Unix() - 10, "exp": now.Add(2 * time.Hour).Unix(),
		"video": map[string]any{"room": RoomName(chatID), "roomJoin": true, "canPublish": true, "canSubscribe": true, "canPublishData": true},
	}
	s.audit.Log(userID, "call.join", RoomName(chatID), "ok", "")
	return SignHS256(claims, s.apiSecret)
}

func SignHS256(claims map[string]any, secret string) (string, error) {
	enc := base64.RawURLEncoding
	h := enc.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	b, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	unsigned := h + "." + enc.EncodeToString(b)
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(unsigned))
	return unsigned + "." + enc.EncodeToString(m.Sum(nil)), nil
}
