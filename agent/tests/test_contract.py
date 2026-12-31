"""Go core <-> Python agent contract fixtures.

``api/fixtures/run_request.json`` and ``api/fixtures/run_response.json`` are
validated from both sides: a Go test (``core/internal/agentclient/client_test.go``)
unmarshals them into the client structs and round-trips them, and this test
validates the same files with the pydantic models. A renamed, dropped or added
field fails one of the two suites.
"""
from __future__ import annotations

import json
from pathlib import Path

from app.schemas import RunRequest, RunResponse

FIXTURES = Path(__file__).resolve().parents[2] / "api" / "fixtures"


def _load(name: str) -> dict:
    return json.loads((FIXTURES / name).read_text(encoding="utf-8"))


def test_run_request_fixture_validates_against_agent_schema() -> None:
    data = _load("run_request.json")
    req = RunRequest.model_validate(data)

    assert req.run_id and req.tenant_id and req.conversation_id and req.message_id and req.tool_token
    assert req.text
    assert req.channel == "web"
    assert [m.role for m in req.history] == ["user", "assistant"]
    assert req.settings.business_name == "کلینیک آرام"
    assert req.settings.tone == "friendly"
    assert req.settings.discount_cap_percent == 10
    assert set(req.settings.working_hours) == {"sat", "sun", "mon", "tue", "wed", "thu", "fri"}
    assert req.settings.working_hours["fri"] is None
    assert req.settings.working_hours["sat"] == {"open": "10:00", "close": "20:00"}

    # Drift guard: the fixture may not carry a field the model does not know.
    assert set(data) <= set(RunRequest.model_fields), set(data) - set(RunRequest.model_fields)
    assert set(data["settings"]) <= set(type(req.settings).model_fields)


def test_run_response_fixture_validates_against_agent_schema() -> None:
    data = _load("run_response.json")
    resp = RunResponse.model_validate(data)

    assert resp.reply
    assert resp.handoff is False
    assert resp.provider == "openai" and resp.model == "gpt-4o-mini"
    assert [d.action for d in resp.decisions] == ["tool_call", "agent_reply"]
    assert resp.guard_violations and resp.guard_violations[0].rule == "unverified_price"
    assert [t.name for t in resp.tool_calls] == ["search_catalog", "handoff_to_human"]
    assert resp.tool_calls[0].ok is True
    assert resp.tool_calls[1].ok is False and "tool_unavailable" in resp.tool_calls[1].error
    assert [e.type for e in resp.events] == ["decision", "tool_call", "decision", "guard_violation"]
    assert [e.step for e in resp.events] == [1, 1, 2, 2]
    assert resp.events[1].tool_name == "search_catalog"
    assert resp.events[1].payload["duration_ms"] == 12
    assert resp.usage["prompt_tokens"] == 120
    assert resp.usage["completion_tokens"] == 45

    assert set(data) <= set(RunResponse.model_fields), set(data) - set(RunResponse.model_fields)
    assert set(data["decisions"][0]) <= set(type(resp.decisions[0]).model_fields)
    assert set(data["guard_violations"][0]) <= set(type(resp.guard_violations[0]).model_fields)
    assert set(data["tool_calls"][0]) <= set(type(resp.tool_calls[0]).model_fields)
    assert set(data["events"][0]) <= set(type(resp.events[0]).model_fields)
