// Package jalali converts between Gregorian and Jalali (Solar Hijri) dates.
// The conversion is a direct port of the well-known jalaali-js algorithm and
// is valid for the years 1800–2250, which comfortably covers business use.
package jalali

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // embed tzdata so Asia/Tehran works on minimal containers and Windows
)

var tehran = mustLoad("Asia/Tehran")

func mustLoad(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return loc
}

// Tehran returns the Asia/Tehran location used for all business-hours logic.
func Tehran() *time.Location { return tehran }

var breaks = []int{-61, 9, 38, 199, 426, 686, 756, 818, 1111, 1181, 1210, 1635, 2060, 2097, 2192, 2262, 2324, 2394, 2456, 3178}

func div(a, b int) int { return a / b }
func mod(a, b int) int { return a - div(a, b)*b }

type cal struct {
	leap, gy, march int
}

func jalCal(jy int, withoutLeap bool) cal {
	bl := len(breaks)
	gy := jy + 621
	leapJ := -14
	jp := breaks[0]
	jump := 0
	for i := 1; i < bl; i++ {
		jm := breaks[i]
		jump = jm - jp
		if jy < jm {
			break
		}
		leapJ += div(jump, 33)*8 + div(mod(jump, 33), 4)
		jp = jm
	}
	n := jy - jp
	leapJ += div(n, 33)*8 + div(mod(n, 33)+3, 4)
	if mod(jump, 33) == 4 && jump-n == 4 {
		leapJ++
	}
	leapG := div(gy, 4) - div((div(gy, 100)+1)*3, 4) - 150
	march := 20 + leapJ - leapG
	leap := 0
	if !withoutLeap {
		if jump-n < 6 {
			n = n - jump + div(jump+4, 33)*33
		}
		leap = mod(mod(n+1, 33)-1, 4)
		if leap == -1 {
			leap = 4
		}
	}
	return cal{leap: leap, gy: gy, march: march}
}

func g2d(gy, gm, gd int) int {
	d := div((gy+div(gm-8, 6)+100100)*1461, 4) + div(153*mod(gm+9, 12)+2, 5) + gd - 34840408
	return d - div(div(gy+100100+div(gm-8, 6), 100)*3, 4) + 752
}

func d2g(jdn int) (gy, gm, gd int) {
	j := 4*jdn + 139361631
	j = j + div(div(4*jdn+183187720, 146097)*3, 4)*4 - 3908
	i := div(mod(j, 1461), 4)*5 + 308
	gd = div(mod(i, 153), 5) + 1
	gm = mod(div(i, 153), 12) + 1
	gy = div(j, 1461) - 100100 + div(8-gm, 6)
	return
}

func j2d(jy, jm, jd int) int {
	r := jalCal(jy, true)
	return g2d(r.gy, 3, r.march) + (jm-1)*31 - div(jm, 7)*(jm-7) + jd - 1
}

func d2j(jdn int) (jy, jm, jd int) {
	gy := func() int { g, _, _ := d2g(jdn); return g }()
	jy = gy - 621
	r := jalCal(jy, false)
	jdn1f := g2d(gy, 3, r.march)
	k := jdn - jdn1f
	if k >= 0 {
		if k <= 185 {
			return jy, 1 + div(k, 31), mod(k, 31) + 1
		}
		k -= 186
	} else {
		jy--
		k += 179
		if r.leap == 1 {
			k++
		}
	}
	return jy, 7 + div(k, 30), mod(k, 30) + 1
}

// ToJalali converts a Gregorian date to Jalali.
func ToJalali(gy, gm, gd int) (jy, jm, jd int) {
	return d2j(g2d(gy, gm, gd))
}

// FromJalali converts a Jalali date to Gregorian.
func FromJalali(jy, jm, jd int) (gy, gm, gd int) {
	return d2g(j2d(jy, jm, jd))
}

// DateOf returns the Tehran-midnight time for a Jalali date.
func DateOf(jy, jm, jd int) time.Time {
	gy, gm, gd := FromJalali(jy, jm, jd)
	return time.Date(gy, time.Month(gm), gd, 0, 0, 0, 0, tehran)
}

// Of returns the Jalali date of the instant in Tehran.
func Of(t time.Time) (jy, jm, jd int) {
	t = t.In(tehran)
	return ToJalali(t.Year(), int(t.Month()), t.Day())
}

// ParseDate parses "YYYY/MM/DD" (ASCII or Persian digits) into Tehran midnight.
func ParseDate(s string) (time.Time, error) {
	s = strings.TrimSpace(NormalizeDigits(s))
	s = strings.ReplaceAll(s, "-", "/")
	parts := strings.Split(s, "/")
	if len(parts) != 3 {
		return time.Time{}, errors.New("invalid Jalali date")
	}
	jy, e1 := strconv.Atoi(parts[0])
	jm, e2 := strconv.Atoi(parts[1])
	jd, e3 := strconv.Atoi(parts[2])
	if e1 != nil || e2 != nil || e3 != nil || jy < 1300 || jy > 1500 || jm < 1 || jm > 12 || jd < 1 || jd > 31 {
		return time.Time{}, errors.New("invalid Jalali date")
	}
	return DateOf(jy, jm, jd), nil
}

var monthNames = []string{"فروردین", "اردیبهشت", "خرداد", "تیر", "مرداد", "شهریور", "مهر", "آبان", "آذر", "دی", "بهمن", "اسفند"}
var weekdayNames = map[time.Weekday]string{
	time.Saturday: "شنبه", time.Sunday: "یکشنبه", time.Monday: "دوشنبه", time.Tuesday: "سه‌شنبه",
	time.Wednesday: "چهارشنبه", time.Thursday: "پنجشنبه", time.Friday: "جمعه",
}

// MonthName returns the Persian month name (1..12).
func MonthName(jm int) string {
	if jm < 1 || jm > 12 {
		return ""
	}
	return monthNames[jm-1]
}

// WeekdayName returns the Persian weekday name for a Tehran instant.
func WeekdayName(t time.Time) string { return weekdayNames[t.In(tehran).Weekday()] }

// FormatDate returns "۸ دی ۱۴۰۵".
func FormatDate(t time.Time) string {
	jy, jm, jd := Of(t)
	return fmt.Sprintf("%s %s %s", ToPersianDigits(strconv.Itoa(jd)), MonthName(jm), ToPersianDigits(strconv.Itoa(jy)))
}

// FormatNumeric returns "۱۴۰۵/۱۰/۰۸".
func FormatNumeric(t time.Time) string {
	jy, jm, jd := Of(t)
	return ToPersianDigits(fmt.Sprintf("%04d/%02d/%02d", jy, jm, jd))
}

// FormatDateTime returns "سه‌شنبه ۸ دی ۱۴۰۵ ساعت ۱۰:۰۰" in Tehran.
func FormatDateTime(t time.Time) string {
	lt := t.In(tehran)
	return fmt.Sprintf("%s %s ساعت %s", WeekdayName(lt), FormatDate(lt), ToPersianDigits(lt.Format("15:04")))
}

// NormalizeDigits converts Persian and Arabic-Indic digits to ASCII.
func NormalizeDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '۰' && r <= '۹':
			b.WriteRune('0' + (r - '۰'))
		case r >= '٠' && r <= '٩':
			b.WriteRune('0' + (r - '٠'))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ToPersianDigits converts ASCII digits to Persian digits.
func ToPersianDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune('۰' + (r - '0'))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// FormatToman formats an amount as "۲۵۰٬۰۰۰ تومان".
func FormatToman(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := strconv.FormatInt(n, 10)
	var out []byte
	for i, c := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, "٬"...)
		}
		out = append(out, c)
	}
	prefix := ""
	if neg {
		prefix = "-"
	}
	return prefix + ToPersianDigits(string(out)) + " تومان"
}
