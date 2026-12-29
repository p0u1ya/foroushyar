// Package channel contains outbound channel adapters. All channels implement
// the Adapter interface so the inbox/worker never branches on channel type.
package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

var (
	ErrNotConfigured = errors.New("channel not configured")
	ErrUnsupported   = errors.New("unsupported channel")
)

type Adapter interface {
	Type() string
	Send(ctx context.Context, credentialsJSON, externalID, text string) (string, error)
}

type Registry struct {
	adapters map[string]Adapter
}

func NewRegistry(adapters ...Adapter) *Registry {
	r := &Registry{adapters: map[string]Adapter{}}
	for _, a := range adapters {
		r.adapters[a.Type()] = a
	}
	return r
}

func (r *Registry) Send(ctx context.Context, channelType, credentialsJSON, externalID, text string) (string, error) {
	a, ok := r.adapters[channelType]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrUnsupported, channelType)
	}
	return a.Send(ctx, credentialsJSON, externalID, text)
}

// --- Telegram ---------------------------------------------------------------

type Telegram struct {
	BaseURL string
	HTTP    *http.Client
}

func NewTelegram(baseURL string) *Telegram {
	if baseURL == "" {
		baseURL = "https://api.telegram.org"
	}
	return &Telegram{BaseURL: strings.TrimRight(baseURL, "/"), HTTP: &http.Client{Timeout: 20 * time.Second}}
}

type TelegramUser struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Username  string `json:"username"`
}

type TelegramChat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

type TelegramVoice struct {
	FileID   string `json:"file_id"`
	Duration int    `json:"duration"`
	MimeType string `json:"mime_type"`
}

type TelegramMessage struct {
	MessageID int64          `json:"message_id"`
	From      *TelegramUser  `json:"from"`
	Chat      *TelegramChat  `json:"chat"`
	Date      int64          `json:"date"`
	Text      string         `json:"text"`
	Voice     *TelegramVoice `json:"voice"`
}

type TelegramUpdate struct {
	UpdateID int64            `json:"update_id"`
	Message  *TelegramMessage `json:"message"`
}

type TelegramFile struct {
	FileID   string `json:"file_id"`
	FilePath string `json:"file_path"`
	FileSize int64  `json:"file_size"`
}

type tgResponse struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	Description string          `json:"description"`
	ErrorCode   int             `json:"error_code"`
}

func (t *Telegram) call(ctx context.Context, token, method string, payload any) (json.RawMessage, error) {
	if token == "" {
		return nil, errors.New("telegram bot token missing")
	}
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s/bot%s/%s", t.BaseURL, token, method), body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("telegram %s: %w", method, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	var parsed tgResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("telegram %s: status %d, invalid response", method, resp.StatusCode)
	}
	if !parsed.OK {
		return nil, fmt.Errorf("telegram %s: %s (%d)", method, parsed.Description, parsed.ErrorCode)
	}
	return parsed.Result, nil
}

func (t *Telegram) GetMe(ctx context.Context, token string) (TelegramUser, error) {
	var u TelegramUser
	raw, err := t.call(ctx, token, "getMe", nil)
	if err != nil {
		return u, err
	}
	err = json.Unmarshal(raw, &u)
	return u, err
}

func (t *Telegram) SetWebhook(ctx context.Context, token, url, secret string) error {
	_, err := t.call(ctx, token, "setWebhook", map[string]any{
		"url": url, "secret_token": secret, "allowed_updates": []string{"message"},
	})
	return err
}

func (t *Telegram) SendMessage(ctx context.Context, token string, chatID int64, text string) (string, error) {
	raw, err := t.call(ctx, token, "sendMessage", map[string]any{"chat_id": chatID, "text": text})
	if err != nil {
		return "", err
	}
	var res struct {
		MessageID int64 `json:"message_id"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d", res.MessageID), nil
}

func (t *Telegram) GetFile(ctx context.Context, token, fileID string) (TelegramFile, error) {
	var f TelegramFile
	raw, err := t.call(ctx, token, "getFile", map[string]any{"file_id": fileID})
	if err != nil {
		return f, err
	}
	err = json.Unmarshal(raw, &f)
	return f, err
}

// DownloadFile fetches a Telegram file (voice notes are capped at 20 MB).
func (t *Telegram) DownloadFile(ctx context.Context, token, filePath string) ([]byte, error) {
	if token == "" || filePath == "" {
		return nil, errors.New("missing telegram file path")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/file/bot%s/%s", t.BaseURL, token, filePath), nil)
	if err != nil {
		return nil, err
	}
	resp, err := t.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("telegram file download: status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 20<<20))
}

type TelegramAdapter struct {
	Client *Telegram
}

func (a *TelegramAdapter) Type() string { return "telegram" }

type telegramCredentials struct {
	BotToken string `json:"bot_token"`
}

func ParseTelegramCredentials(credentialsJSON string) (string, error) {
	var c telegramCredentials
	if err := json.Unmarshal([]byte(credentialsJSON), &c); err != nil || c.BotToken == "" {
		return "", errors.New("invalid telegram credentials")
	}
	return c.BotToken, nil
}

func (a *TelegramAdapter) Send(ctx context.Context, credentialsJSON, externalID, text string) (string, error) {
	token, err := ParseTelegramCredentials(credentialsJSON)
	if err != nil {
		return "", err
	}
	var chatID int64
	if _, err := fmt.Sscan(externalID, &chatID); err != nil || chatID == 0 {
		return "", errors.New("invalid telegram chat id")
	}
	return a.Client.SendMessage(ctx, token, chatID, text)
}

// --- Web chat ---------------------------------------------------------------

// WebAdapter is a no-op transport: outbound web-chat messages are persisted in
// the messages table and picked up by the visitor's polling loop.
type WebAdapter struct{}

func (WebAdapter) Type() string { return "web" }
func (WebAdapter) Send(ctx context.Context, credentialsJSON, externalID, text string) (string, error) {
	return "", nil
}

// --- Instagram (Phase 2 placeholder) ---------------------------------------

// InstagramAdapter keeps the official-API integration behind the same
// interface. It fails closed until an approved Meta app is configured.
type InstagramAdapter struct{}

func (InstagramAdapter) Type() string { return "instagram" }
func (InstagramAdapter) Send(ctx context.Context, credentialsJSON, externalID, text string) (string, error) {
	return "", fmt.Errorf("%w: instagram official API access is not enabled for this deployment", ErrNotConfigured)
}
