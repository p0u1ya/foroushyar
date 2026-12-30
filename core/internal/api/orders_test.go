package api

import (
	"reflect"
	"testing"
)

func TestNormalizePhone(t *testing.T) {
	valid := map[string]string{
		"09123456789":     "09123456789",
		"۰۹۱۲۳۴۵۶۷۸۹":     "09123456789", // Persian digits
		"٠٩١٢٣٤٥٦٧٨٩":     "09123456789", // Arabic-Indic digits
		"+989123456789":   "09123456789",
		"00989123456789":  "09123456789",
		"989123456789":    "09123456789",
		"9123456789":      "09123456789",
		"0912 345 6789":   "09123456789",
		"0912-345-6789":   "09123456789",
		" 09123456789 ":   "09123456789",
		"(0912) 345 6789": "09123456789",
	}
	for in, want := range valid {
		got, ok := normalizePhone(in)
		if !ok || got != want {
			t.Errorf("normalizePhone(%q) = %q, %v; want %q, true", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "12345", "08123456789", "0912345678", "091234567890", "abcdefghijk", "0912abc6789"} {
		if got, ok := normalizePhone(in); ok {
			t.Errorf("normalizePhone(%q) = %q, true; want invalid", in, got)
		}
	}
}

func TestDeliveryMissing(t *testing.T) {
	if got := deliveryMissing("سارا", "09123456789", "تهران، خیابان ولیعصر"); len(got) != 0 {
		t.Fatalf("complete delivery reported missing %v", got)
	}
	if got := deliveryMissing("", "09123456789", "تهران"); !reflect.DeepEqual(got, []string{"recipient_name"}) {
		t.Fatalf("missing name: got %v", got)
	}
	if got := deliveryMissing("سارا", "  ", ""); !reflect.DeepEqual(got, []string{"phone", "address"}) {
		t.Fatalf("missing phone+address: got %v", got)
	}
	if got := deliveryMissing("", "", ""); len(got) != 3 {
		t.Fatalf("all missing: got %v", got)
	}
}
