from __future__ import annotations

import os
from dataclasses import dataclass


def _env_bool(name: str, default: bool = False) -> bool:
    raw = os.getenv(name)
    if raw is None or raw.strip() == "":
        return default
    return raw.strip().lower() in {"1", "true", "yes", "on"}


@dataclass
class Settings:
    environment: str = "development"
    internal_api_token: str = ""
    core_base_url: str = "http://localhost:8080"
    llm_provider: str = "mock"  # mock | openai
    llm_base_url: str = "https://api.openai.com/v1"
    llm_api_key: str = ""
    llm_model: str = "gpt-4o-mini"
    llm_timeout_seconds: float = 300.0  # generous so slow real-LLM providers finish; never retried
    llm_temperature: float = 0.2
    stt_provider: str = "none"  # none | openai | mock
    stt_base_url: str = "https://api.openai.com/v1"
    stt_api_key: str = ""
    stt_model: str = "whisper-1"
    max_tool_rounds: int = 8
    max_tool_calls: int = 24
    max_reply_chars: int = 4000
    tool_timeout_seconds: float = 15.0
    # Demo/test only: shrink every LLM request (compact prompt, only the tools
    # relevant to the current step, last few history messages + short summary,
    # one-line tool descriptions). Off by default so production keeps the full
    # prompt, all tools and the full history window.
    compact_requests: bool = False

    @classmethod
    def from_env(cls) -> "Settings":
        provider = os.getenv("LLM_PROVIDER", "").strip().lower()
        api_key = os.getenv("LLM_API_KEY", "")
        if not provider:
            provider = "openai" if api_key else "mock"
        stt_provider = os.getenv("STT_PROVIDER", "").strip().lower()
        stt_key = os.getenv("STT_API_KEY", "")
        if not stt_provider:
            stt_provider = "openai" if stt_key else "none"
        return cls(
            environment=os.getenv("APP_ENV", "development").strip().lower(),
            internal_api_token=os.getenv("INTERNAL_API_TOKEN", ""),
            core_base_url=os.getenv("CORE_BASE_URL", "http://localhost:8080").rstrip("/"),
            llm_provider=provider,
            llm_base_url=os.getenv("LLM_BASE_URL", "https://api.openai.com/v1").rstrip("/"),
            llm_api_key=api_key,
            llm_model=os.getenv("LLM_MODEL", "gpt-4o-mini"),
            llm_timeout_seconds=float(os.getenv("LLM_TIMEOUT_SECONDS", "300")),
            llm_temperature=float(os.getenv("LLM_TEMPERATURE", "0.2")),
            stt_provider=stt_provider,
            stt_base_url=os.getenv("STT_BASE_URL", "https://api.openai.com/v1").rstrip("/"),
            stt_api_key=stt_key,
            stt_model=os.getenv("STT_MODEL", "whisper-1"),
            max_tool_rounds=int(os.getenv("MAX_TOOL_ROUNDS", "8")),
            max_tool_calls=int(os.getenv("MAX_TOOL_CALLS", "24")),
            max_reply_chars=int(os.getenv("MAX_REPLY_CHARS", "4000")),
            tool_timeout_seconds=float(os.getenv("TOOL_TIMEOUT_SECONDS", "15")),
            compact_requests=_env_bool("LLM_COMPACT_REQUESTS", False),
        )

    def validate(self) -> None:
        if not self.internal_api_token:
            raise ValueError("INTERNAL_API_TOKEN is required")
        if self.llm_provider not in {"mock", "openai"}:
            raise ValueError("LLM_PROVIDER must be 'mock' or 'openai'")
        if self.stt_provider not in {"none", "openai", "mock"}:
            raise ValueError("STT_PROVIDER must be 'none', 'openai' or 'mock'")
        if self.llm_provider == "openai" and not self.llm_api_key:
            raise ValueError("LLM_API_KEY is required when LLM_PROVIDER=openai")
        if self.stt_provider == "openai" and not self.stt_api_key:
            raise ValueError("STT_API_KEY is required when STT_PROVIDER=openai")
        if self.environment == "production":
            if self.llm_provider == "mock":
                raise ValueError("LLM_PROVIDER=mock is not allowed in production")
            if self.stt_provider == "mock":
                raise ValueError("STT_PROVIDER=mock is not allowed in production")
