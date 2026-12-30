from fastapi.testclient import TestClient

import app.main as main_module
from app.main import create_app
from app.providers import MockProvider, ProviderError
from app.stt import MockSTT, NoneSTT
from tests.fakes import FakeCore, ScriptedProvider

TOKEN = "test-internal-token"
AUTH = {"X-Internal-Token": TOKEN}


def make_client(settings, *, provider=None, stt=None):
    app = create_app(settings, provider=provider or MockProvider(), stt=stt or MockSTT())
    return TestClient(app)


def run_payload(text="سلام قیمت کرم آبرسان صورت چنده؟"):
    return {
        "run_id": "run_1",
        "tenant_id": "t1",
        "conversation_id": "c1",
        "message_id": "m1",
        "channel": "web",
        "text": text,
        "history": [],
        "settings": {"business_name": "کلینیک آرام", "tone": "friendly", "discount_cap_percent": 10},
        "tool_token": "scoped-tool-token",
    }


def test_health_and_metrics_are_public(settings):
    client = make_client(settings)
    assert client.get("/healthz").json() == {"status": "ok", "service": "agent"}
    ready = client.get("/readyz").json()
    assert ready["status"] == "ok" and ready["provider"] == "mock" and ready["stt"] == "mock"
    metrics = client.get("/metrics")
    assert metrics.status_code == 200
    assert "fy_agent_service_runs_total" in metrics.text


def test_agent_run_requires_internal_token(settings, monkeypatch):
    monkeypatch.setattr(main_module, "ToolClient", lambda *a, **k: FakeCore())
    client = make_client(settings)
    assert client.post("/v1/agent/run", json=run_payload()).status_code == 401
    assert client.post("/v1/agent/run", json=run_payload(), headers={"X-Internal-Token": "wrong"}).status_code == 401
    assert client.post("/v1/agent/run", json=run_payload()).json()["error"]["code"] == "unauthorized"


def test_agent_run_uses_scoped_tool_token_and_returns_trace(settings, monkeypatch):
    captured = {}
    core = FakeCore()

    def fake_tool_client(base_url, token, timeout=15.0):
        captured.update(base_url=base_url, token=token, timeout=timeout)
        return core

    monkeypatch.setattr(main_module, "ToolClient", fake_tool_client)
    client = make_client(settings)
    resp = client.post("/v1/agent/run", json=run_payload(), headers=AUTH)
    assert resp.status_code == 200
    body = resp.json()
    assert "۲۸۵٬۰۰۰ تومان" in body["reply"]
    assert body["handoff"] is False
    assert body["provider"] == "mock"
    assert body["guard_violations"] == []
    assert body["tool_calls"][0]["name"] == "search_catalog"
    assert body["tool_calls"][0]["ok"] is True
    assert body["decisions"][0]["action"] == "tool_call"
    assert captured == {"base_url": settings.core_base_url, "token": "scoped-tool-token", "timeout": settings.tool_timeout_seconds}


def test_agent_run_validation_error(settings, monkeypatch):
    monkeypatch.setattr(main_module, "ToolClient", lambda *a, **k: FakeCore())
    client = make_client(settings)
    payload = run_payload()
    payload.pop("text")
    assert client.post("/v1/agent/run", json=payload, headers=AUTH).status_code == 422


def test_agent_run_hands_off_when_provider_is_down(settings, monkeypatch):
    from app.orchestrator import SAFE_LLM_FAILURE_REPLY

    core = FakeCore()
    monkeypatch.setattr(main_module, "ToolClient", lambda *a, **k: core)
    provider = ScriptedProvider([ProviderError("llm returned HTTP 503")])
    client = make_client(settings, provider=provider)
    resp = client.post("/v1/agent/run", json=run_payload(), headers=AUTH)
    # One attempt, then an honest handoff: no 503, so the core queue does not retry.
    assert resp.status_code == 200
    body = resp.json()
    assert body["reply"] == SAFE_LLM_FAILURE_REPLY
    assert body["handoff"] is True
    assert [d["action"] for d in body["decisions"]] == ["llm_error", "auto_handoff"]
    assert len(provider.calls) == 1
    assert len(core.called("handoff_to_human")) == 1


def test_stt_transcribe_with_mock_provider(settings):
    client = make_client(settings)
    resp = client.post(
        "/v1/stt/transcribe",
        headers=AUTH,
        files={"file": ("voice.ogg", "MOCK:سلام قیمت کرم مرطوب چنده؟".encode("utf-8"), "audio/ogg")},
    )
    assert resp.status_code == 200
    assert resp.json() == {"text": "سلام قیمت کرم مرطوب چنده؟", "provider": "mock"}


def test_stt_requires_token_and_handles_errors(settings):
    client = make_client(settings)
    files = {"file": ("voice.ogg", b"MOCK:hi", "audio/ogg")}
    assert client.post("/v1/stt/transcribe", files=files).status_code == 401
    assert client.post("/v1/stt/transcribe", headers=AUTH, files={"file": ("voice.ogg", b"", "audio/ogg")}).status_code == 400

    unconfigured = make_client(settings, stt=NoneSTT())
    resp = unconfigured.post("/v1/stt/transcribe", headers=AUTH, files={"file": ("voice.ogg", b"audio", "audio/ogg")})
    assert resp.status_code == 503
    assert resp.json()["error"]["code"] == "stt_not_configured"
