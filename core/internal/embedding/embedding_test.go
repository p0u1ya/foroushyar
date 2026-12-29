package embedding

import (
	"math"
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	got := Normalize("  كرم‌آبرسان  چربِي ۱۲۳! ")
	want := "کرم ابرسان چربی 123"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestEmbeddingSimilarity(t *testing.T) {
	a := Embed("کرم مرطوب کننده صورت")
	b := Embed("کرم مرطوب صورت")
	c := Embed("کابل شارژ سریع تایپ سی")
	ab, ac := Cosine(a, b), Cosine(a, c)
	if ab <= ac {
		t.Fatalf("expected related texts closer: ab=%f ac=%f", ab, ac)
	}
	if math.Abs(Cosine(a, a)-1) > 1e-9 {
		t.Fatal("self cosine must be 1")
	}
	lit := VectorLiteral(Embed("تست"))
	if !strings.HasPrefix(lit, "[") || !strings.HasSuffix(lit, "]") {
		t.Fatalf("bad literal: %s", lit)
	}
}
