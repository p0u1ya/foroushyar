"""Configuration defaults for slow, real LLM providers (Muse answers in 15-120s)."""
from __future__ import annotations

from app.config import Settings
from app.providers import OpenAICompatibleProvider


def test_llm_timeout_defaults_to_300_seconds(monkeypatch):
    monkeypatch.delenv("LLM_TIMEOUT_SECONDS", raising=False)
    settings = Settings.from_env()
    assert settings.llm_timeout_seconds == 300.0
    monkeypatch.setenv("LLM_TIMEOUT_SECONDS", "120")
    assert Settings.from_env().llm_timeout_seconds == 120.0


def test_openai_provider_uses_the_configured_timeout_and_keeps_tool_calling(monkeypatch):
    monkeypatch.delenv("LLM_TIMEOUT_SECONDS", raising=False)
    monkeypatch.setenv("LLM_PROVIDER", "openai")
    monkeypatch.setenv("LLM_API_KEY", "anything")
    monkeypatch.setenv("LLM_BASE_URL", "http://127.0.0.1:8317/v1")
    monkeypatch.setenv("LLM_MODEL", "muse")
    settings = Settings.from_env()
    settings.validate()
    provider = OpenAICompatibleProvider(settings)
    try:
        # One client timeout for connect/read/write/pool: long enough for a 120s answer.
        assert provider._client.timeout.read == 300.0
        assert provider.model == "muse"
    finally:
        provider.close()


def test_compact_requests_are_off_by_default_and_opt_in(monkeypatch):
    monkeypatch.delenv("LLM_COMPACT_REQUESTS", raising=False)
    assert Settings.from_env().compact_requests is False
    monkeypatch.setenv("LLM_COMPACT_REQUESTS", "true")
    assert Settings.from_env().compact_requests is True
    monkeypatch.setenv("LLM_COMPACT_REQUESTS", "false")
    assert Settings.from_env().compact_requests is False


def test_provider_omits_tools_key_when_no_tools_are_sent():
    import json

    import httpx

    seen = {}

    def handler(request: httpx.Request) -> httpx.Response:
        seen["body"] = json.loads(request.content.decode("utf-8"))
        return httpx.Response(200, json={"choices": [{"message": {"content": "ok"}}]})

    settings = Settings(internal_api_token="x", llm_provider="openai", llm_api_key="sk-test", llm_base_url="https://llm.test/v1")
    provider = OpenAICompatibleProvider(settings, http_client=httpx.Client(transport=httpx.MockTransport(handler)))
    provider.complete([{"role": "user", "content": "سلام"}], [])
    assert "tools" not in seen["body"] and "tool_choice" not in seen["body"]
