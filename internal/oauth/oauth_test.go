package oauth

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestLoadSignerAndClientSecretPersist(t *testing.T) {
	dir := t.TempDir()
	s1, err := LoadSigner(dir)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := LoadSigner(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s1.kid != s2.kid {
		t.Fatalf("kid changed across reload: %q vs %q", s1.kid, s2.kid)
	}
	sec1, err := LoadClientSecret(dir)
	if err != nil {
		t.Fatal(err)
	}
	sec2, err := LoadClientSecret(dir)
	if err != nil {
		t.Fatal(err)
	}
	if sec1 == "" || sec1 != sec2 {
		t.Fatalf("client secret mismatch: %q vs %q", sec1, sec2)
	}
}

func TestSignVerifyAndRejects(t *testing.T) {
	s, err := LoadSigner(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tok, err := s.Sign(Claims{
		Sub:       "user1",
		Iss:       Issuer,
		Aud:       ClientID,
		Exp:       now.Add(5 * time.Minute).Unix(),
		Iat:       now.Unix(),
		JTI:       "jti1",
		Household: "home1",
	})
	if err != nil {
		t.Fatal(err)
	}
	claims, err := s.Verify(tok, now)
	if err != nil {
		t.Fatal(err)
	}
	if claims.Sub != "user1" || claims.Household != "home1" {
		t.Fatalf("unexpected claims: %+v", claims)
	}
	if _, err := s.Verify(tok, now.Add(6*time.Minute)); err == nil {
		t.Fatal("expected expired token rejection")
	}
	parts := strings.Split(tok, ".")
	parts[2] = parts[2][:len(parts[2])-2] + "AA"
	if _, err := s.Verify(strings.Join(parts, "."), now); err == nil {
		t.Fatal("expected tampered signature rejection")
	}
	other, err := LoadSigner(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Verify(tok, now); err == nil {
		t.Fatal("expected wrong kid/key rejection")
	}
	var jwks struct {
		Keys []map[string]string `json:"keys"`
	}
	if err := json.Unmarshal(s.JWKS(), &jwks); err != nil {
		t.Fatal(err)
	}
	if len(jwks.Keys) != 1 || jwks.Keys[0]["kid"] != s.kid || jwks.Keys[0]["alg"] != "EdDSA" {
		t.Fatalf("unexpected jwks: %+v", jwks)
	}
}
