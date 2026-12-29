package api

import (
	"testing"
	"time"

	"github.com/foroushyar/foroushyar/core/internal/jalali"
)

func tehranDate(y int, m time.Month, d, hh, mm int) time.Time {
	return time.Date(y, m, d, hh, mm, 0, 0, jalali.Tehran())
}

func TestGenerateSlots(t *testing.T) {
	day := &workingDay{Open: "10:00", Close: "12:00"}
	date := tehranDate(2026, 12, 29, 0, 0)
	now := tehranDate(2026, 12, 29, 10, 10) // earliest = 10:40 → 10:00 skipped
	booked := []BookedRange{{Start: tehranDate(2026, 12, 29, 11, 0), End: tehranDate(2026, 12, 29, 11, 30)}}
	slots := GenerateSlots(now, date, day, 30, booked)
	if len(slots) != 1 {
		t.Fatalf("want 1 slot (11:30), got %d: %+v", len(slots), slots)
	}
	if got := slots[0].Start.In(jalali.Tehran()).Format("15:04"); got != "11:30" {
		t.Fatalf("slot start %s", got)
	}
	if got := GenerateSlots(now, date, nil, 30, nil); len(got) != 0 {
		t.Fatal("closed day must produce no slots")
	}
}

func TestWithinWorkingHours(t *testing.T) {
	day := &workingDay{Open: "10:00", Close: "12:00"}
	if !WithinWorkingHours(tehranDate(2026, 12, 29, 11, 0), 60, day) {
		t.Fatal("11:00-12:00 should fit")
	}
	if WithinWorkingHours(tehranDate(2026, 12, 29, 11, 30), 60, day) {
		t.Fatal("11:30-12:30 should not fit")
	}
	if WithinWorkingHours(tehranDate(2026, 12, 29, 9, 0), 60, day) {
		t.Fatal("before open should not fit")
	}
}

func TestParseRequestedDate(t *testing.T) {
	now := tehranDate(2026, 12, 29, 14, 0) // 1405/10/08
	cases := map[string]string{
		"":           "2026-12-29",
		"today":      "2026-12-29",
		"امروز":      "2026-12-29",
		"tomorrow":   "2026-12-30",
		"فردا":       "2026-12-30",
		"2026-12-31": "2026-12-31",
		"1405/10/10": "2026-12-31",
		"۱۴۰۵/۱۰/۱۱": "2027-01-01",
	}
	for in, want := range cases {
		got, err := ParseRequestedDate(in, now)
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		if got.Format("2006-01-02") != want {
			t.Fatalf("%q: got %s want %s", in, got.Format("2006-01-02"), want)
		}
	}
	for _, bad := range []string{"yesterday", "2020-01-01", "1405/13/40", "not-a-date", "2027-03-01"} {
		if _, err := ParseRequestedDate(bad, now); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}
