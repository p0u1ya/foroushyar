package api

import (
	"strings"
	"testing"
)

func TestReminderText(t *testing.T) {
	defaultText := reminderText("", "سارا", "پاکسازی صورت", "چهارشنبه ۹ دی ۱۴۰۵ ساعت ۱۰:۰۰")
	for _, want := range []string{"سارا", "پاکسازی صورت", "چهارشنبه ۹ دی ۱۴۰۵ ساعت ۱۰:۰۰"} {
		if !strings.Contains(defaultText, want) {
			t.Errorf("default reminder text %q is missing %q", defaultText, want)
		}
	}
	custom := reminderText("سلام {name}، نوبت {service} در {time} است.", "علی", "مشاوره پوست", "فردا ۱۰:۰۰")
	if custom != "سلام علی، نوبت مشاوره پوست در فردا ۱۰:۰۰ است." {
		t.Errorf("custom reminder text = %q", custom)
	}
	if got := reminderText("   ", "علی", "مشاوره", "فردا"); !strings.Contains(got, "علی") {
		t.Errorf("blank template should fall back to the default, got %q", got)
	}
}

func TestParseTehranDate(t *testing.T) {
	d, err := parseTehranDate("2027-01-02")
	if err != nil {
		t.Fatalf("valid date rejected: %v", err)
	}
	if d.Format("2006-01-02") != "2027-01-02" || d.Hour() != 0 {
		t.Errorf("unexpected parsed date: %v", d)
	}
	for _, bad := range []string{"", "2027/01/02", "tomorrow", "2027-13-40"} {
		if _, err := parseTehranDate(bad); err == nil {
			t.Errorf("parseTehranDate(%q) should fail", bad)
		}
	}
}
