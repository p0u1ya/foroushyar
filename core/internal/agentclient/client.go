// Package agentclient is the typed HTTP boundary between the Go core and the
// Python agent service. The contract is documented in api/openapi.yaml.
package agentclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"time"
)

type HistoryMessage struct {
	Role    string `json:"role"` // "user" or "assistant"
	Content string `json:"content"`
}

type AgentSettings struct {
	BusinessName       string          `json:"business_name"`
	Tone               string          `json:"tone"`
	DiscountCapPercent int             `json:"discount_cap_percent"`
	WorkingHours       json.RawMessage `json:"working_hours"`
	DeliveryPolicy     string          `json:"delivery_policy"`
	Language           string          `json:"language"`
}

type RunRequest struct {
	RunID          string           `json:"run_id"`
	TenantID       string           `json:"tenant_id"`
	ConversationID string           `json:"conversation_id"`
	MessageID      string           `json:"message_id"`
	Channel        string           `json:"channel"`
	Text           string           `json:"text"`
	History        []HistoryMessage `json:"history"`
	Settings       AgentSettings    `json:"settings"`
	ToolToken      string           `json:"tool_token"`
}

type Decision struct {
	Step   int            `json:"step"`
	Action string         `json:"action"`
	Detail string         `json:"detail,omitempty"`
	Data   map[string]any `json:"data,omitempty"`
}

type GuardViolation struct {
	Rule   string `json:"rule"`
	Detail string `json:"detail"`
}

type ToolCallSummary struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments,omitempty"`
	OK        bool           `json:"ok"`
	Error     string         `json:"error,omitempty"`
}

// RunEvent is one entry of the agent's ordered run trace. The worker persists
// these in slice order so agent_events ids match logical execution order.
type RunEvent struct {
	Step     int            `json:"step"`
	Type     string         `json:"type"`
	ToolName string         `json:"tool_name,omitempty"`
	Payload  map[string]any `json:"payload,omitempty"`
	At       *time.Time     `json:"at,omitempty"`
}

type RunResponse struct {
	Reply           string             `json:"reply"`
	Handoff         bool               `json:"handoff"`
	Provider        string             `json:"provider"`
	Model           string             `json:"model"`
	Decisions       []Decision         `json:"decisions"`
	GuardViolations []GuardViolation   `json:"guard_violations"`
	ToolCalls       []ToolCallSummary  `json:"tool_calls"`
	Events          []RunEvent         `json:"events,omitempty"`
	Usage           map[string]float64 `json:"usage,omitempty"`
}

type STTResponse struct {
	Text     string `json:"text"`
	Provider string `json:"provider"`
}

type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("agent service returned %d: %s", e.Status, e.Body)
}

type Client struct {
	BaseURL       string
	InternalToken string
	HTTP          *http.Client
}

func New(baseURL, internalToken string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 75 * time.Second
	}
	return &Client{BaseURL: baseURL, InternalToken: internalToken, HTTP: &http.Client{Timeout: timeout}}
}

func (c *Client) Run(ctx context.Context, req RunRequest) (*RunResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/agent/run", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Internal-Token", c.InternalToken)
	resp, err := c.HTTP.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("call agent service: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &APIError{Status: resp.StatusCode, Body: truncate(string(raw), 500)}
	}
	var out RunResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode agent response: %w", err)
	}
	return &out, nil
}

func (c *Client) Transcribe(ctx context.Context, filename string, audio []byte) (*STTResponse, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return nil, err
	}
	if _, err := fw.Write(audio); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/stt/transcribe", &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Internal-Token", c.InternalToken)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call stt: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, &APIError{Status: resp.StatusCode, Body: truncate(string(raw), 500)}
	}
	var out STTResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
