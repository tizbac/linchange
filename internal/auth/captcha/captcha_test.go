package captcha

import (
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

// codeFromToken opens the challenge the way the server does, so the test can
// answer it without the package exposing the answer.
func codeFromToken(t *testing.T, m *Manager, token string) string {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		t.Fatalf("token is not base64url: %v", err)
	}
	nonce, sealed := raw[:m.aead.NonceSize()], raw[m.aead.NonceSize():]
	plain, err := m.aead.Open(nil, nonce, sealed, nil)
	if err != nil {
		t.Fatalf("token does not open: %v", err)
	}
	return string(plain[9:])
}

func TestChallengeVerifiesOnlyItsOwnAnswerBeforeExpiry(t *testing.T) {
	m, err := New(10 * time.Minute)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	base := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	now := base
	m.now = func() time.Time { return now }

	challenge, err := m.Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if !strings.HasPrefix(challenge.Image, "data:image/svg+xml;base64,") {
		t.Errorf("image is not an SVG data URL: %.40q", challenge.Image)
	}
	code := codeFromToken(t, m, challenge.Token)
	if len(code) != codeLen {
		t.Fatalf("code length = %d, want %d", len(code), codeLen)
	}

	if !m.Verify(challenge.Token, code) {
		t.Error("the right answer was refused")
	}
	// A solved challenge is single-use: replaying the same token must not
	// authorize a second action.
	if m.Verify(challenge.Token, strings.ToLower(code)) {
		t.Error("a replayed challenge was accepted")
	}

	// Case insensitivity and wrong/truncated answers are checked on fresh
	// challenges rather than a token already spent above.
	second, err := m.Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	secondCode := codeFromToken(t, m, second.Token)
	if !m.Verify(second.Token, strings.ToLower(secondCode)) {
		t.Error("case should not matter")
	}
	third, err := m.Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	thirdCode := codeFromToken(t, m, third.Token)
	if m.Verify(third.Token, thirdCode+"X") {
		t.Error("a wrong answer was accepted")
	}
	if m.Verify(third.Token[:len(third.Token)-1], thirdCode) {
		t.Error("a truncated token was accepted")
	}

	// Expiry is checked independently of reuse, with a fresh unused challenge
	// for each clock case: accepted before the deadline, rejected at it and
	// after it.
	now = base
	beforeChallenge, err := m.Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	beforeCode := codeFromToken(t, m, beforeChallenge.Token)
	now = base.Add(10*time.Minute - time.Second)
	if !m.Verify(beforeChallenge.Token, beforeCode) {
		t.Error("a challenge just before its expiry was refused")
	}

	now = base
	deadlineChallenge, err := m.Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	deadlineCode := codeFromToken(t, m, deadlineChallenge.Token)
	now = base.Add(10 * time.Minute)
	if m.Verify(deadlineChallenge.Token, deadlineCode) {
		t.Error("a challenge at its expiry deadline was accepted")
	}

	now = base
	afterChallenge, err := m.Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	afterCode := codeFromToken(t, m, afterChallenge.Token)
	now = base.Add(10*time.Minute + time.Second)
	if m.Verify(afterChallenge.Token, afterCode) {
		t.Error("an expired challenge was accepted")
	}
}

func TestExpiryIsSealedIntoTheToken(t *testing.T) {
	m, err := New(time.Minute)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	m.now = func() time.Time { return time.Unix(1_700_000_000, 0) }
	challenge, err := m.Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}

	raw, err := base64.RawURLEncoding.DecodeString(challenge.Token)
	if err != nil {
		t.Fatalf("token is not base64url: %v", err)
	}
	nonce, sealed := raw[:m.aead.NonceSize()], raw[m.aead.NonceSize():]
	plain, err := m.aead.Open(nil, nonce, sealed, nil)
	if err != nil {
		t.Fatalf("token does not open: %v", err)
	}
	expires := int64(binary.BigEndian.Uint64(plain[1:9]))
	if want := m.now().Add(time.Minute).Unix(); expires != want {
		t.Errorf("sealed expiry = %d, want %d", expires, want)
	}
}
