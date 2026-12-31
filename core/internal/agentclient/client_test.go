package agentclient

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The fixtures in api/fixtures are validated from both sides of the boundary:
// this test unmarshals them into the Go client types, and agent/tests/test_contract.py
// validates the same files with the pydantic models. A renamed, dropped or
// added field fails one of the two suites.

func loadFixture(t *testing.T, name string) ([]byte, map[string]any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "api", "fixtures", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	var generic map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatalf("fixture %s is not a JSON object: %v", name, err)
	}
	return raw, generic
}

// assertRoundTrip re-marshals the typed value and requires it to equal the
// fixture exactly, so no field can be silently dropped or renamed on the Go side.
func assertRoundTrip(t *testing.T, v any, want map[string]any) {
	t.Helper()
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal round-trip: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round-trip changed the contract:\n got: %#v\nwant: %#v", got, want)
	}
}

func TestRunRequestFixtureMatchesContract(t *testing.T) {
	raw, generic := loadFixture(t, "run_request.json")
	var req RunRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		t.Fatalf("unmarshal run_request.json: %v", err)
	}
	if req.RunID == "" || req.TenantID == "" || req.ConversationID == "" || req.MessageID == "" || req.ToolToken == "" {
		t.Fatalf("fixture is missing required identity fields: %+v", req)
	}
	if req.Text == "" || req.Channel != "web" {
		t.Fatalf("unexpected text/channel: %q / %q", req.Text, req.Channel)
	}
	if len(req.History) != 2 || req.History[0].Role != "user" || req.History[1].Role != "assistant" {
		t.Fatalf("unexpected history: %+v", req.History)
	}
	if req.Settings.BusinessName == "" || req.Settings.DiscountCapPercent != 10 || req.Settings.Tone != "friendly" || req.Settings.Language != "fa" {
		t.Fatalf("unexpected settings: %+v", req.Settings)
	}
	var hours map[string]*struct {
		Open  string `json:"open"`
		Close string `json:"close"`
	}
	if err := json.Unmarshal(req.Settings.WorkingHours, &hours); err != nil {
		t.Fatalf("working_hours is not the expected JSON object: %v", err)
	}
	if len(hours) != 7 || hours["fri"] != nil || hours["sat"] == nil || hours["sat"].Open != "10:00" {
		t.Fatalf("unexpected working_hours: %+v", hours)
	}
	assertRoundTrip(t, req, generic)
}

func TestRunResponseFixtureMatchesContract(t *testing.T) {
	raw, generic := loadFixture(t, "run_response.json")
	var resp RunResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal run_response.json: %v", err)
	}
	if resp.Reply == "" || resp.Provider != "openai" || resp.Model != "gpt-4o-mini" || resp.Handoff {
		t.Fatalf("unexpected header fields: %+v", resp)
	}
	if len(resp.Decisions) != 2 || resp.Decisions[0].Action != "tool_call" || resp.Decisions[1].Action != "agent_reply" {
		t.Fatalf("unexpected decisions: %+v", resp.Decisions)
	}
	if len(resp.GuardViolations) != 1 || resp.GuardViolations[0].Rule != "unverified_price" {
		t.Fatalf("unexpected guard_violations: %+v", resp.GuardViolations)
	}
	if len(resp.ToolCalls) != 2 || resp.ToolCalls[0].Name != "search_catalog" || !resp.ToolCalls[0].OK {
		t.Fatalf("unexpected tool_calls: %+v", resp.ToolCalls)
	}
	if resp.ToolCalls[1].OK || resp.ToolCalls[1].Error == "" {
		t.Fatalf("failed tool call must carry ok=false and an error: %+v", resp.ToolCalls[1])
	}
	if len(resp.Events) != 4 {
		t.Fatalf("unexpected events: %+v", resp.Events)
	}
	if resp.Events[0].Type != "decision" || resp.Events[0].Step != 1 || resp.Events[0].At == nil {
		t.Fatalf("unexpected first event: %+v", resp.Events[0])
	}
	if resp.Events[1].Type != "tool_call" || resp.Events[1].ToolName != "search_catalog" {
		t.Fatalf("unexpected tool_call event: %+v", resp.Events[1])
	}
	if got := resp.Events[1].Payload["duration_ms"]; got != float64(12) {
		t.Fatalf("unexpected duration_ms payload: %#v", got)
	}
	if resp.Usage["prompt_tokens"] != 120 || resp.Usage["completion_tokens"] != 45 {
		t.Fatalf("unexpected usage: %+v", resp.Usage)
	}
	assertRoundTrip(t, resp, generic)
}
