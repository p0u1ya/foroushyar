package cryptoutil

import "testing"

func TestEncryptDecrypt(t *testing.T) {
	ct, err := Encrypt("unit-test-passphrase", `{"bot_token":"123:secret"}`)
	if err != nil {
		t.Fatal(err)
	}
	if ct == "" || ct == `{"bot_token":"123:secret"}` {
		t.Fatal("ciphertext not encrypted")
	}
	pt, err := Decrypt("unit-test-passphrase", ct)
	if err != nil || pt != `{"bot_token":"123:secret"}` {
		t.Fatalf("decrypt: %q %v", pt, err)
	}
	if _, err := Decrypt("wrong-passphrase", ct); err == nil {
		t.Fatal("wrong key decrypted ciphertext")
	}
}
