import httpx
import pytest

from app.config import Settings
from app.stt import MockSTT, NoneSTT, OpenAISTT, STTError, STTNotConfigured, build_stt


def test_mock_stt_uses_mock_prefix_payload():
    assert MockSTT().transcribe("voice.ogg", "MOCK:سلام قیمت چنده؟".encode("utf-8")) == "سلام قیمت چنده؟"


def test_mock_stt_maps_filename_keywords():
    stt = MockSTT()
    assert "نوبت" in stt.transcribe("booking.ogg", b"\x00\x01")
    assert "تخفیف" in stt.transcribe("discount.ogg", b"\x00\x01")
    assert "قیمت" in stt.transcribe("unknown.ogg", b"\x00\x01")


def test_none_stt_fails_loudly():
    with pytest.raises(STTNotConfigured):
        NoneSTT().transcribe("voice.ogg", b"x")


def test_build_stt_selects_provider():
    assert isinstance(build_stt(Settings(internal_api_token="x", stt_provider="mock")), MockSTT)
    assert isinstance(build_stt(Settings(internal_api_token="x", stt_provider="none")), NoneSTT)
    assert isinstance(build_stt(Settings(internal_api_token="x", stt_provider="openai", stt_api_key="sk")), OpenAISTT)


def test_openai_stt_posts_multipart_with_persian_language():
    seen = {}

    def handler(request: httpx.Request) -> httpx.Response:
        seen["url"] = str(request.url)
        seen["auth"] = request.headers.get("authorization")
        seen["content_type"] = request.headers.get("content-type", "")
        seen["body"] = request.content
        return httpx.Response(200, json={"text": "  سلام قیمت کرم چنده  "})

    settings = Settings(internal_api_token="x", stt_provider="openai", stt_api_key="sk-stt", stt_base_url="https://stt.test/v1", stt_model="whisper-1")
    stt = OpenAISTT(settings, http_client=httpx.Client(transport=httpx.MockTransport(handler)))
    text = stt.transcribe("voice.ogg", b"OggS-fake-audio", "audio/ogg")
    assert text == "سلام قیمت کرم چنده"
    assert seen["url"] == "https://stt.test/v1/audio/transcriptions"
    assert seen["auth"] == "Bearer sk-stt"
    assert "multipart/form-data" in seen["content_type"]
    assert b'name="model"' in seen["body"] and b"whisper-1" in seen["body"]
    assert b'name="language"' in seen["body"] and b"\r\n\r\nfa\r\n" in seen["body"]
    assert b"OggS-fake-audio" in seen["body"]


def test_openai_stt_errors():
    def unauthorized(request: httpx.Request) -> httpx.Response:
        return httpx.Response(401, json={"error": {"message": "bad key"}})

    def garbage(request: httpx.Request) -> httpx.Response:
        return httpx.Response(200, text="<html>oops</html>")

    def timeout(request: httpx.Request) -> httpx.Response:
        raise httpx.ReadTimeout("slow", request=request)

    settings = Settings(internal_api_token="x", stt_provider="openai", stt_api_key="sk", stt_base_url="https://stt.test/v1")
    for handler in (unauthorized, garbage, timeout):
        stt = OpenAISTT(settings, http_client=httpx.Client(transport=httpx.MockTransport(handler)))
        with pytest.raises(STTError):
            stt.transcribe("voice.ogg", b"audio")
