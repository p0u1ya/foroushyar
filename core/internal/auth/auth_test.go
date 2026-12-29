package auth

import (
	"strings"
	"testing"
	"time"
)

func TestUserTokenRoundTripAndTamper(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	secret := "0123456789abcdef0123456789abcdef"
	tok, err := SignUserToken(secret, UserClaims{Sub: "u1", Bid: "b1", Role: "owner", Email: "a@b.c"}, time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	c, err := ParseUserToken(secret, tok, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if c.Bid != "b1" || c.Role != "owner" || c.Sub != "u1" {
		t.Fatalf("unexpected claims: %+v", c)
	}
	if _, err := ParseUserToken(secret, tok, now.Add(2*time.Hour)); err != ErrExpiredToken {
		t.Fatalf("want expired, got %v", err)
	}
	parts := strings.Split(tok, ".")
	parts[1] = parts[1] + "x"
	if _, err := ParseUserToken(secret, strings.Join(parts, "."), now); err == nil {
		t.Fatal("tampered token accepted")
	}
	if _, err := ParseUserToken("another-secret-0000000000000000", tok, now); err == nil {
		t.Fatal("wrong secret accepted")
	}
}

func TestToolTokenCannotBeUsedAsUserToken(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	secret := "0123456789abcdef0123456789abcdef"
	tok, _ := SignToolToken(secret, ToolClaims{Bid: "b1", Cid: "c1", Rid: "r1"}, time.Minute, now)
	if _, err := ParseUserToken(secret, tok, now); err == nil {
		t.Fatal("tool token accepted as user token")
	}
	tc, err := ParseToolToken(secret, tok, now)
	if err != nil || tc.Rid != "r1" || tc.Bid != "b1" {
		t.Fatalf("tool token parse: %+v %v", tc, err)
	}
}

func TestPasswordHashing(t *testing.T) {
	h, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(h, "correct horse battery staple") {
		t.Fatal("valid password rejected")
	}
	if CheckPassword(h, "wrong") {
		t.Fatal("invalid password accepted")
	}
}
