package channel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTelegramAdapterSendAndFile(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if r.URL.Path == "/file/bot123:abc/voice/file.oga" {
			_, _ = w.Write([]byte("OGGDATA"))
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		if r.URL.Path == "/bot123:abc/sendMessage" {
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":42}}`))
			return
		}
		if r.URL.Path == "/bot123:abc/getMe" {
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":1,"is_bot":true,"username":"shop_bot"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":false,"description":"bad","error_code":400}`))
	}))
	defer srv.Close()

	tg := NewTelegram(srv.URL)
	reg := NewRegistry(&TelegramAdapter{Client: tg}, WebAdapter{})
	creds, _ := json.Marshal(map[string]string{"bot_token": "123:abc"})
	id, err := reg.Send(context.Background(), "telegram", string(creds), "-100123", "سلام")
	if err != nil {
		t.Fatal(err)
	}
	if id != "42" || gotPath != "/bot123:abc/sendMessage" || gotBody["chat_id"] != float64(-100123) {
		t.Fatalf("unexpected send: id=%s path=%s body=%v", id, gotPath, gotBody)
	}
	me, err := tg.GetMe(context.Background(), "123:abc")
	if err != nil || me.Username != "shop_bot" {
		t.Fatalf("getMe: %+v %v", me, err)
	}
	data, err := tg.DownloadFile(context.Background(), "123:abc", "voice/file.oga")
	if err != nil || string(data) != "OGGDATA" {
		t.Fatalf("download: %q %v", data, err)
	}
	if _, err := reg.Send(context.Background(), "telegram", string(creds), "not-a-chat", "x"); err == nil {
		t.Fatal("invalid chat id accepted")
	}
}

func TestWebAdapterAndUnknownChannel(t *testing.T) {
	reg := NewRegistry(WebAdapter{})
	if _, err := reg.Send(context.Background(), "web", "", "visitor", "hi"); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Send(context.Background(), "instagram", "", "x", "hi"); err == nil {
		t.Fatal("unconfigured channel should fail closed")
	}
}
