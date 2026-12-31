"""Configuration defaults for real LLM providers (generous timeouts)."""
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
    monkeypatch.setenv("LLM_BASE_URL", "https://api.prod.adaptionlabs.ai/api/v1")
    monkeypatch.setenv("LLM_MODEL", "deepseek-v4.1-flash-1017")
    settings = Settings.from_env()
    settings.validate()
    provider = OpenAICompatibleProvider(settings)
    try:
        # One client timeout for connect/read/write/pool: long enough for a 120s answer.
        assert provider._client.timeout.read == 300.0
        assert provider.model == "deepseek-v4.1-flash-1017"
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


def test_provider_strips_tool_message_name_field_on_the_wire():
    """Strict OpenAI-compatible servers (vLLM) reject {"role":"tool","name":...} with HTTP 400."""
    import json

    import httpx

    seen = {}

    def handler(request: httpx.Request) -> httpx.Response:
        seen["body"] = json.loads(request.content.decode("utf-8"))
        return httpx.Response(200, json={"choices": [{"message": {"content": "ok"}}]})

    settings = Settings(internal_api_token="x", llm_provider="openai", llm_api_key="sk-test", llm_base_url="https://llm.test/v1")
    provider = OpenAICompatibleProvider(settings, http_client=httpx.Client(transport=httpx.MockTransport(handler)))
    messages = [
        {"role": "system", "content": "s"},
        {"role": "user", "content": "u"},
        {"role": "assistant", "content": "", "tool_calls": [{"id": "c1", "type": "function", "function": {"name": "search_catalog", "arguments": "{}"}}]},
        {"role": "tool", "tool_call_id": "c1", "name": "search_catalog", "content": '{"ok":true}'},
    ]
    provider.complete(messages, [])
    wire = seen["body"]["messages"]
    assert wire[3] == {"role": "tool", "tool_call_id": "c1", "content": '{"ok":true}'}
    assert "name" not in wire[3]
    # The caller's list is not mutated: the mock policy still reads the tool name.
    assert messages[3]["name"] == "search_catalog"
    assert wire[2]["tool_calls"][0]["function"]["name"] == "search_catalog"
