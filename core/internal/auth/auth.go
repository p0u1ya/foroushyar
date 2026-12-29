// Package auth implements password hashing and compact HMAC-SHA256 tokens.
// We intentionally keep the token format small and explicit: HS256 only, with
// constant-time signature checks and separate token types for owners/operators
// and scoped agent tool calls.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

var (
	ErrInvalidToken = errors.New("invalid token")
	ErrExpiredToken = errors.New("token expired")
)

type UserClaims struct {
	Sub   string `json:"sub"`
	Bid   string `json:"bid"`
	Role  string `json:"role"`
	Email string `json:"email"`
	Typ   string `json:"typ"`
	Iat   int64  `json:"iat"`
	Exp   int64  `json:"exp"`
}

type ToolClaims struct {
	Bid string `json:"bid"`
	Cid string `json:"cid"`
	Rid string `json:"rid"`
	Typ string `json:"typ"`
	Iat int64  `json:"iat"`
	Exp int64  `json:"exp"`
}

type header struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
}

func HashPassword(password string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(b), err
}

func CheckPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

func SignUserToken(secret string, c UserClaims, ttl time.Duration, now time.Time) (string, error) {
	c.Typ = "access"
	c.Iat = now.Unix()
	c.Exp = now.Add(ttl).Unix()
	return sign(secret, c)
}

func ParseUserToken(secret, token string, now time.Time) (UserClaims, error) {
	var c UserClaims
	if err := parse(secret, token, &c); err != nil {
		return c, err
	}
	if c.Typ != "access" || c.Sub == "" || c.Bid == "" {
		return c, ErrInvalidToken
	}
	if c.Role != "owner" && c.Role != "operator" {
		return c, ErrInvalidToken
	}
	if c.Exp <= now.Unix() {
		return c, ErrExpiredToken
	}
	return c, nil
}

func SignToolToken(secret string, c ToolClaims, ttl time.Duration, now time.Time) (string, error) {
	c.Typ = "tool"
	c.Iat = now.Unix()
	c.Exp = now.Add(ttl).Unix()
	return sign(secret, c)
}

func ParseToolToken(secret, token string, now time.Time) (ToolClaims, error) {
	var c ToolClaims
	if err := parse(secret, token, &c); err != nil {
		return c, err
	}
	if c.Typ != "tool" || c.Bid == "" || c.Cid == "" || c.Rid == "" {
		return c, ErrInvalidToken
	}
	if c.Exp <= now.Unix() {
		return c, ErrExpiredToken
	}
	return c, nil
}

func sign(secret string, claims any) (string, error) {
	h, err := json.Marshal(header{Alg: "HS256", Typ: "JWT"})
	if err != nil {
		return "", err
	}
	p, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	unsigned := enc.EncodeToString(h) + "." + enc.EncodeToString(p)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(unsigned))
	return unsigned + "." + enc.EncodeToString(mac.Sum(nil)), nil
}

func parse(secret, token string, out any) error {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ErrInvalidToken
	}
	enc := base64.RawURLEncoding
	hb, err := enc.DecodeString(parts[0])
	if err != nil {
		return ErrInvalidToken
	}
	var h header
	if err := json.Unmarshal(hb, &h); err != nil || h.Alg != "HS256" || h.Typ != "JWT" {
		return ErrInvalidToken
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(parts[0] + "." + parts[1]))
	sig, err := enc.DecodeString(parts[2])
	if err != nil || !hmac.Equal(sig, mac.Sum(nil)) {
		return ErrInvalidToken
	}
	pb, err := enc.DecodeString(parts[1])
	if err != nil {
		return ErrInvalidToken
	}
	if err := json.Unmarshal(pb, out); err != nil {
		return ErrInvalidToken
	}
	return nil
}

// RandomToken returns a URL-safe random string with n bytes of entropy.
func RandomToken(n int) string {
	if n <= 0 {
		n = 24
	}
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// SafeEqual compares two strings without leaking length-independent timing.
func SafeEqual(a, b string) bool {
	return hmac.Equal([]byte(a), []byte(b))
}
