"""Test bootstrap: must run before any `app.*` import so settings validate."""
import os

os.environ.setdefault("INTERNAL_API_TOKEN", "test-internal-token")
os.environ.setdefault("LLM_PROVIDER", "mock")
os.environ.setdefault("STT_PROVIDER", "mock")
os.environ.setdefault("APP_ENV", "test")
os.environ.setdefault("CORE_BASE_URL", "http://core.test")

import pytest  # noqa: E402

from app.config import Settings  # noqa: E402


@pytest.fixture
def settings() -> Settings:
    return Settings(
        environment="test",
        internal_api_token="test-internal-token",
        core_base_url="http://core.test",
        llm_provider="mock",
        stt_provider="mock",
        max_tool_rounds=8,
        max_tool_calls=24,
        tool_timeout_seconds=5.0,
    )
