package token

import (
	"strings"
	"testing"
	"time"
)

const secret = "0123456789abcdef0123456789abcdef"

func TestGatewayRoundTrip(t *testing.T) {
	s, _ := NewSigner(secret)
	tok, _, err := s.IssueGateway("u1", "w1", "sb1", "s1")
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.VerifyGateway(tok)
	if err != nil {
		t.Fatal(err)
	}
	if c.Subject != "u1" || c.WorkspaceID != "w1" || c.SandboxID != "sb1" || c.ID == "" {
		t.Fatalf("claims %+v", c)
	}
}

func TestGatewayRejectsCookieToken(t *testing.T) {
	s, _ := NewSigner(secret)
	tok, _, _ := s.IssueSession("u1", time.Hour)
	if _, err := s.VerifyGateway(tok); err == nil {
		t.Fatal("a login cookie must not open a gateway session")
	}
}

func TestExpiry(t *testing.T) {
	s, _ := NewSigner(secret)
	tok, _, _ := s.IssueGateway("u1", "w1", "sb1", "s1")
	s.now = func() time.Time { return time.Now().Add(GatewayTTL + time.Minute) }
	if _, err := s.VerifyGateway(tok); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expected expiry error, got %v", err)
	}
}

func TestWrongKey(t *testing.T) {
	a, _ := NewSigner(secret)
	b, _ := NewSigner(strings.Repeat("x", 32))
	tok, _, _ := a.IssueSession("u1", time.Hour)
	if _, err := b.VerifySession(tok); err == nil {
		t.Fatal("expected signature failure")
	}
}

func TestShortSecret(t *testing.T) {
	if _, err := NewSigner("short"); err == nil {
		t.Fatal("expected error")
	}
}
