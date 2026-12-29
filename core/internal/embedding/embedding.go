// Package embedding provides a deterministic, dependency-free text embedding
// used for pgvector semantic retrieval over a tenant's catalog. It is a
// hashed character-trigram + token bag, not a neural model: good for fuzzy
// lexical matching in Persian and easy to swap for a neural embedder later.
package embedding

import (
	"hash/fnv"
	"math"
	"strconv"
	"strings"
	"unicode"
)

const Dim = 128

// Normalize lowercases, unifies Arabic/Persian letters and digits, and strips
// punctuation and diacritics.
func Normalize(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= '۰' && r <= '۹':
			b.WriteRune('0' + (r - '۰'))
		case r >= '٠' && r <= '٩':
			b.WriteRune('0' + (r - '٠'))
		case r == 'ي' || r == 'ى' || r == 'ئ':
			b.WriteRune('ی')
		case r == 'ك':
			b.WriteRune('ک')
		case r == 'ة' || r == 'ۀ':
			b.WriteRune('ه')
		case r == 'أ' || r == 'إ' || r == 'آ' || r == 'ٱ':
			b.WriteRune('ا')
		case r == 'ؤ':
			b.WriteRune('و')
		case r == '\u200c' || r == '\u200f' || r == '\u200e':
			b.WriteRune(' ')
		case unicode.Is(unicode.Mn, r):
			continue
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		default:
			b.WriteRune(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func add(vec []float64, token string, weight float64) {
	h := fnv.New64a()
	_, _ = h.Write([]byte(token))
	sum := h.Sum64()
	idx := int(sum % Dim)
	sign := 1.0
	if (sum>>32)&1 == 1 {
		sign = -1
	}
	vec[idx] += sign * weight
}

// Embed returns an L2-normalized Dim-dimensional vector.
func Embed(text string) []float64 {
	vec := make([]float64, Dim)
	norm := Normalize(text)
	for _, tok := range strings.Fields(norm) {
		add(vec, "t:"+tok, 1.0)
		runes := []rune(tok)
		if len(runes) >= 3 {
			padded := append([]rune{'^'}, append(runes, '$')...)
			for i := 0; i+3 <= len(padded); i++ {
				add(vec, "g:"+string(padded[i:i+3]), 0.35)
			}
		}
	}
	var norm2 float64
	for _, v := range vec {
		norm2 += v * v
	}
	if norm2 == 0 {
		// Keep a valid unit vector for empty input so cosine distance is defined.
		vec[0] = 1
		return vec
	}
	n := math.Sqrt(norm2)
	for i := range vec {
		vec[i] /= n
	}
	return vec
}

// Cosine returns cosine similarity between two equal-length vectors.
func Cosine(a, b []float64) float64 {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	var dot, na, nb float64
	for i := 0; i < n; i++ {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / math.Sqrt(na*nb)
}

// VectorLiteral formats an embedding as a pgvector literal.
func VectorLiteral(v []float64) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(formatFloat(x))
	}
	b.WriteByte(']')
	return b.String()
}

func formatFloat(x float64) string {
	// Six decimals are plenty for cosine search and keep the literal compact.
	if math.Abs(x) < 0.0000005 {
		return "0"
	}
	return strings.TrimRight(strings.TrimRight(strconv.FormatFloat(x, 'f', 6, 64), "0"), ".")
}
