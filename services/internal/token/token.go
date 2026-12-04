// Package token issues and verifies the short-lived gateway session tokens
// (ARCHITECTURE.md §3.3: JWT, 5 min, bound to workspace + sandbox, single
// use) and the API's login-session cookies.
package token

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	GatewayAudience = "unpilot-gateway"
	CookieAudience  = "unpilot-api"
	GatewayTTL      = 5 * time.Minute
)

type Signer struct {
	key []byte
	now func() time.Time
}

func NewSigner(secret string) (*Signer, error) {
	if len(secret) < 32 {
		return nil, errors.New("token: secret must be at least 32 bytes (set UNPILOT_SECRET)")
	}
	return &Signer{key: []byte(secret), now: time.Now}, nil
}

// GatewayClaims authorize one WebSocket connection to one sandbox.
type GatewayClaims struct {
	WorkspaceID string `json:"ws"`
	SandboxID   string `json:"sb"`
	SessionID   string `json:"sid"`
	jwt.RegisteredClaims
}

// SessionClaims are carried in the API login cookie.
type SessionClaims struct {
	jwt.RegisteredClaims
}

func RandomID(prefix string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}

func (s *Signer) IssueGateway(userID, workspaceID, sandboxID, sessionID string) (string, time.Time, error) {
	now := s.now()
	exp := now.Add(GatewayTTL)
	c := GatewayClaims{
		WorkspaceID: workspaceID, SandboxID: sandboxID, SessionID: sessionID,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID,
			Audience:  jwt.ClaimStrings{GatewayAudience},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
			ID:        RandomID("jti_"),
		},
	}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(s.key)
	return tok, exp, err
}

func (s *Signer) VerifyGateway(raw string) (*GatewayClaims, error) {
	var c GatewayClaims
	_, err := jwt.ParseWithClaims(raw, &c, s.keyFunc,
		jwt.WithAudience(GatewayAudience), jwt.WithValidMethods([]string{"HS256"}),
		jwt.WithExpirationRequired(), jwt.WithTimeFunc(s.now))
	if err != nil {
		return nil, fmt.Errorf("token: %w", err)
	}
	if c.SandboxID == "" || c.WorkspaceID == "" || c.Subject == "" || c.ID == "" {
		return nil, errors.New("token: incomplete claims")
	}
	return &c, nil
}

func (s *Signer) IssueSession(userID string, ttl time.Duration) (string, time.Time, error) {
	now := s.now()
	exp := now.Add(ttl)
	c := SessionClaims{RegisteredClaims: jwt.RegisteredClaims{
		Subject:   userID,
		Audience:  jwt.ClaimStrings{CookieAudience},
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(exp),
	}}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(s.key)
	return tok, exp, err
}

func (s *Signer) VerifySession(raw string) (string, error) {
	var c SessionClaims
	_, err := jwt.ParseWithClaims(raw, &c, s.keyFunc,
		jwt.WithAudience(CookieAudience), jwt.WithValidMethods([]string{"HS256"}),
		jwt.WithExpirationRequired(), jwt.WithTimeFunc(s.now))
	if err != nil {
		return "", fmt.Errorf("token: %w", err)
	}
	if c.Subject == "" {
		return "", errors.New("token: no subject")
	}
	return c.Subject, nil
}

func (s *Signer) keyFunc(*jwt.Token) (any, error) { return s.key, nil }
