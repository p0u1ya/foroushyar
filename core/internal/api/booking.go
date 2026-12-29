package api

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/foroushyar/foroushyar/core/internal/jalali"
)

// Slot is a bookable interval.
type Slot struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// BookedRange is an existing appointment.
type BookedRange struct {
	Start time.Time
	End   time.Time
}

// ParseWorkingHours decodes the working_hours JSON blob.
func ParseWorkingHours(raw json.RawMessage) (map[string]*workingDay, error) {
	var wh map[string]*workingDay
	if err := json.Unmarshal(raw, &wh); err != nil {
		return nil, err
	}
	return wh, nil
}

// DayKey maps Go weekdays to the JSON keys used by working hours.
func DayKey(wd time.Weekday) string {
	switch wd {
	case time.Saturday:
		return "sat"
	case time.Sunday:
		return "sun"
	case time.Monday:
		return "mon"
	case time.Tuesday:
		return "tue"
	case time.Wednesday:
		return "wed"
	case time.Thursday:
		return "thu"
	default:
		return "fri"
	}
}

func parseHM(date time.Time, hm string) (time.Time, error) {
	if !validHHMM(hm) {
		return time.Time{}, errors.New("invalid HH:MM")
	}
	h, _ := strconv.Atoi(hm[:2])
	m, _ := strconv.Atoi(hm[3:])
	loc := date.Location()
	return time.Date(date.Year(), date.Month(), date.Day(), h, m, 0, 0, loc), nil
}

// DayWindow returns the open/close instants for a Tehran calendar day.
func DayWindow(date time.Time, day *workingDay) (time.Time, time.Time, bool, error) {
	if day == nil {
		return time.Time{}, time.Time{}, false, nil
	}
	open, err := parseHM(date, day.Open)
	if err != nil {
		return time.Time{}, time.Time{}, false, err
	}
	closeT, err := parseHM(date, day.Close)
	if err != nil {
		return time.Time{}, time.Time{}, false, err
	}
	if !closeT.After(open) {
		return time.Time{}, time.Time{}, false, errors.New("closing time must be after opening time")
	}
	return open, closeT, true, nil
}

// GenerateSlots lays out back-to-back slots from opening to closing, skipping
// past slots (with a 30-minute lead) and slots overlapping booked ranges.
func GenerateSlots(now time.Time, date time.Time, day *workingDay, durationMinutes int, booked []BookedRange) []Slot {
	if durationMinutes <= 0 {
		return nil
	}
	open, closeT, ok, err := DayWindow(date, day)
	if err != nil || !ok {
		return nil
	}
	dur := time.Duration(durationMinutes) * time.Minute
	earliest := now.Add(30 * time.Minute)
	var slots []Slot
	for start := open; !start.Add(dur).After(closeT); start = start.Add(dur) {
		end := start.Add(dur)
		if start.Before(earliest) {
			continue
		}
		conflict := false
		for _, b := range booked {
			if b.Start.Before(end) && b.End.After(start) {
				conflict = true
				break
			}
		}
		if conflict {
			continue
		}
		slots = append(slots, Slot{Start: start, End: end})
		if len(slots) >= 24 {
			break
		}
	}
	return slots
}

// WithinWorkingHours reports whether [start, start+duration) fits inside the
// day's working window.
func WithinWorkingHours(start time.Time, durationMinutes int, day *workingDay) bool {
	if day == nil || durationMinutes <= 0 {
		return false
	}
	lt := start.In(jalali.Tehran())
	date := time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, jalali.Tehran())
	open, closeT, ok, err := DayWindow(date, day)
	if err != nil || !ok {
		return false
	}
	end := start.Add(time.Duration(durationMinutes) * time.Minute)
	return !start.Before(open) && !end.After(closeT)
}

// ParseRequestedDate accepts "", today, tomorrow, Persian words, Gregorian
// YYYY-MM-DD and Jalali YYYY/MM/DD (ASCII or Persian digits) and returns the
// Tehran midnight of that day. It rejects dates before today or more than 30
// days ahead.
func ParseRequestedDate(raw string, now time.Time) (time.Time, error) {
	nowT := now.In(jalali.Tehran())
	today := time.Date(nowT.Year(), nowT.Month(), nowT.Day(), 0, 0, 0, 0, jalali.Tehran())
	s := strings.TrimSpace(jalali.NormalizeDigits(strings.ToLower(raw)))
	s = strings.ReplaceAll(s, "-", "/")
	var date time.Time
	switch s {
	case "", "today", "امروز":
		date = today
	case "tomorrow", "فردا":
		date = today.AddDate(0, 0, 1)
	default:
		parts := strings.Split(s, "/")
		if len(parts) != 3 {
			return time.Time{}, errors.New("تاریخ نامعتبر است؛ از today، tomorrow، YYYY-MM-DD میلادی یا YYYY/MM/DD شمسی استفاده کنید")
		}
		a, e1 := strconv.Atoi(parts[0])
		b, e2 := strconv.Atoi(parts[1])
		c, e3 := strconv.Atoi(parts[2])
		if e1 != nil || e2 != nil || e3 != nil {
			return time.Time{}, errors.New("تاریخ نامعتبر است")
		}
		if a >= 1300 && a <= 1500 {
			parsed, err := jalali.ParseDate(s)
			if err != nil {
				return time.Time{}, errors.New("تاریخ شمسی نامعتبر است")
			}
			date = parsed
		} else if a >= 2000 && a <= 2200 {
			if b < 1 || b > 12 || c < 1 || c > 31 {
				return time.Time{}, errors.New("تاریخ میلادی نامعتبر است")
			}
			date = time.Date(a, time.Month(b), c, 0, 0, 0, 0, jalali.Tehran())
			if date.Month() != time.Month(b) || date.Day() != c {
				return time.Time{}, errors.New("تاریخ میلادی نامعتبر است")
			}
		} else {
			return time.Time{}, errors.New("سال تاریخ نامعتبر است")
		}
	}
	if date.Before(today) {
		return time.Time{}, errors.New("تاریخ گذشته قابل بررسی نیست")
	}
	if date.After(today.AddDate(0, 0, 30)) {
		return time.Time{}, errors.New("فقط تا ۳۰ روز آینده قابل بررسی است")
	}
	return date, nil
}
