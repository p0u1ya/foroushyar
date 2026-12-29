package jalali

import (
	"testing"
	"time"
)

func TestKnownConversions(t *testing.T) {
	cases := []struct {
		gy, gm, gd int
		jy, jm, jd int
	}{
		{2024, 3, 20, 1403, 1, 1},   // Nowruz 1403
		{2025, 3, 20, 1403, 12, 30}, // 1403 is leap
		{2025, 3, 21, 1404, 1, 1},
		{2026, 3, 21, 1405, 1, 1},
		{2026, 12, 29, 1405, 10, 8},
		{2025, 9, 23, 1404, 7, 1},
		{2026, 3, 20, 1404, 12, 29},
	}
	for _, c := range cases {
		jy, jm, jd := ToJalali(c.gy, c.gm, c.gd)
		if jy != c.jy || jm != c.jm || jd != c.jd {
			t.Errorf("%d-%02d-%02d: got %d/%02d/%02d, want %d/%02d/%02d", c.gy, c.gm, c.gd, jy, jm, jd, c.jy, c.jm, c.jd)
		}
		gy, gm, gd := FromJalali(c.jy, c.jm, c.jd)
		if gy != c.gy || gm != c.gm || gd != c.gd {
			t.Errorf("roundtrip %d/%02d/%02d: got %d-%02d-%02d", c.jy, c.jm, c.jd, gy, gm, gd)
		}
	}
}

func TestRoundTripYear(t *testing.T) {
	for d := time.Date(2025, 1, 1, 0, 0, 0, 0, Tehran()); d.Year() < 2028; d = d.AddDate(0, 0, 1) {
		jy, jm, jd := Of(d)
		got := DateOf(jy, jm, jd)
		if got.Year() != d.Year() || got.Month() != d.Month() || got.Day() != d.Day() {
			t.Fatalf("roundtrip failed for %s -> %d/%d/%d -> %s", d.Format("2006-01-02"), jy, jm, jd, got.Format("2006-01-02"))
		}
	}
}

func TestFormatting(t *testing.T) {
	tm := time.Date(2026, 12, 29, 10, 30, 0, 0, Tehran())
	if got := FormatNumeric(tm); got != "۱۴۰۵/۱۰/۰۸" {
		t.Fatalf("numeric: %s", got)
	}
	if got := FormatDate(tm); got != "۸ دی ۱۴۰۵" {
		t.Fatalf("date: %s", got)
	}
	if got := FormatDateTime(tm); got != "سه‌شنبه ۸ دی ۱۴۰۵ ساعت ۱۰:۳۰" {
		t.Fatalf("datetime: %s", got)
	}
	if got := FormatToman(1250000); got != "۱٬۲۵۰٬۰۰۰ تومان" {
		t.Fatalf("toman: %s", got)
	}
}

func TestParseDate(t *testing.T) {
	d, err := ParseDate("۱۴۰۵/۱۰/۰۸")
	if err != nil {
		t.Fatal(err)
	}
	if d.Year() != 2026 || d.Month() != 12 || d.Day() != 29 {
		t.Fatalf("got %s", d)
	}
	if _, err := ParseDate("1405/13/40"); err == nil {
		t.Fatal("invalid date accepted")
	}
}
