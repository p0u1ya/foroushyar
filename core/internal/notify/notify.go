// Package notify delivers owner-facing notifications through pluggable sinks:
// a Telegram chat with the business bot and a generic JSON webhook.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/foroushyar/foroushyar/core/internal/channel"
)

// Message is one owner notification. Kind is a stable identifier such as
// "order_placed" or "handoff"; Title and Text are Persian and customer-safe.
type Message struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Text  string `json:"text"`
	URL   string `json:"url,omitempty"`
	At    string `json:"at"`
}

type Sink interface {
	Name() string
	Send(ctx context.Context, msg Message) error
}

// FormatText renders a message for chat-style sinks (Telegram).
func FormatText(msg Message) string {
	text := "🔔 " + msg.Title
	if msg.Text != "" {
		text += "\n" + msg.Text
	}
	if msg.URL != "" {
		text += "\n" + msg.URL
	}
	return text
}

// TelegramSink sends the notification to one fixed chat through the business bot.
type TelegramSink struct {
	Token  string
	ChatID int64
	Client *channel.Telegram
}

func (s *TelegramSink) Name() string { return "telegram" }

func (s *TelegramSink) Send(ctx context.Context, msg Message) error {
	_, err := s.Client.SendMessage(ctx, s.Token, s.ChatID, FormatText(msg))
	return err
}

// WebhookSink POSTs the message as JSON to the owner's URL.
type WebhookSink struct {
	URL    string
	Client *http.Client
}

func (s *WebhookSink) Name() string { return "webhook" }

func (s *WebhookSink) Send(ctx context.Context, msg Message) error {
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.URL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "ForoushYar-Notify/1.0")
	resp, err := s.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// Dispatch sends msg to every sink. It reports which sinks succeeded and the
// error of each failed sink; a failing sink never stops the others.
func Dispatch(ctx context.Context, sinks []Sink, msg Message) (sent []string, failed map[string]string) {
	sent = []string{}
	failed = map[string]string{}
	for _, sink := range sinks {
		if err := sink.Send(ctx, msg); err != nil {
			failed[sink.Name()] = err.Error()
		} else {
			sent = append(sent, sink.Name())
		}
	}
	return sent, failed
}
