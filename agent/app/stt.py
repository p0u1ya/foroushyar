"""Speech-to-text providers for Telegram voice notes."""
from __future__ import annotations

from typing import Protocol

import httpx

from .config import Settings


class STTError(Exception):
    pass


class STTNotConfigured(STTError):
    pass


class STTProvider(Protocol):
    name: str

    def transcribe(self, filename: str, audio: bytes, content_type: str = "audio/ogg") -> str: ...


class NoneSTT:
    name = "none"

    def transcribe(self, filename: str, audio: bytes, content_type: str = "audio/ogg") -> str:
        raise STTNotConfigured("STT is not configured for this deployment")


class OpenAISTT:
    """OpenAI-compatible /audio/transcriptions client (Whisper API)."""

    name = "openai"

    def __init__(self, settings: Settings, http_client: httpx.Client | None = None) -> None:
        self.settings = settings
        self._owns_client = http_client is None
        self._client = http_client or httpx.Client(timeout=60.0)

    def close(self) -> None:
        if self._owns_client:
            self._client.close()

    def transcribe(self, filename: str, audio: bytes, content_type: str = "audio/ogg") -> str:
        headers = {"Authorization": f"Bearer {self.settings.stt_api_key}"}
        files = {"file": (filename or "voice.ogg", audio, content_type or "audio/ogg")}
        data = {"model": self.settings.stt_model, "language": "fa", "response_format": "json"}
        try:
            resp = self._client.post(f"{self.settings.stt_base_url}/audio/transcriptions", headers=headers, files=files, data=data)
        except httpx.TimeoutException as exc:
            raise STTError("speech-to-text request timed out") from exc
        except httpx.HTTPError as exc:
            raise STTError(f"speech-to-text transport error: {exc.__class__.__name__}") from exc
        if resp.status_code >= 400:
            raise STTError(f"speech-to-text returned HTTP {resp.status_code}: {resp.text[:300]}")
        try:
            body = resp.json()
            text = str(body.get("text") or "").strip()
        except (ValueError, AttributeError) as exc:
            raise STTError("speech-to-text returned an invalid response") from exc
        return text


class MockSTT:
    """Deterministic test double. Never enabled in production.

    If the audio bytes start with ``MOCK:`` the rest is treated as the UTF-8
    transcript; otherwise the filename picks one of a few fixed Persian
    utterances. This lets tests and evals exercise the voice pipeline without
    shipping a speech model.
    """

    name = "mock"

    _BY_FILENAME = {
        "price": "سلام قیمت کرم مرطوب صورت چنده؟",
        "booking": "برای پاکسازی صورت فردا نوبت خالی دارید؟",
        "discount": "اگر ۲۰ درصد تخفیف بدید سفارش میدم",
        "finglish": "salam gheymat krem abresan chande",
        "handoff": "میخوام با پشتیبان صحبت کنم",
    }

    def transcribe(self, filename: str, audio: bytes, content_type: str = "audio/ogg") -> str:
        if audio.startswith(b"MOCK:"):
            return audio[5:].decode("utf-8", errors="ignore").strip()
        lower = (filename or "").lower()
        for key, text in self._BY_FILENAME.items():
            if key in lower:
                return text
        return "سلام، قیمت کرم آبرسان صورت چنده؟"


def build_stt(settings: Settings) -> STTProvider:
    if settings.stt_provider == "openai":
        return OpenAISTT(settings)
    if settings.stt_provider == "mock":
        return MockSTT()
    return NoneSTT()
