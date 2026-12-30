"""ForoushYar agent service (FastAPI).

Internal-only HTTP service called by the Go core:

    POST /v1/agent/run        run one customer message through the agent
    POST /v1/stt/transcribe   transcribe a voice note (multipart `file`)
    GET  /healthz             liveness
    GET  /readyz              readiness
    GET  /metrics             Prometheus metrics

Every /v1 route requires the shared ``X-Internal-Token`` header. The service
itself holds no tenant data: it reaches the core only through per-run scoped
tool tokens supplied in the request.
"""
from __future__ import annotations

import hmac
import json
import logging
import sys
import time
from typing import Any

from fastapi import FastAPI, File, Request, UploadFile
from fastapi.responses import JSONResponse, Response
from prometheus_client import CONTENT_TYPE_LATEST, Counter, Histogram, generate_latest

from .config import Settings
from .orchestrator import AgentOrchestrator
from .providers import LLMProvider, build_provider
from .schemas import RunRequest, RunResponse, STTResponse
from .stt import STTError, STTNotConfigured, STTProvider, build_stt
from .tool_client import ToolClient

log = logging.getLogger("foroushyar.agent")

RUNS_TOTAL = Counter("fy_agent_service_runs_total", "Agent runs handled", ["provider", "outcome"])
TOOL_CALLS_TOTAL = Counter("fy_agent_service_tool_calls_total", "Tool calls issued by the agent", ["tool", "ok"])
GUARD_VIOLATIONS_TOTAL = Counter("fy_agent_service_guard_violations_total", "Reply guard violations", ["rule"])
STT_TOTAL = Counter("fy_agent_service_stt_total", "Voice transcriptions", ["provider", "outcome"])
RUN_LATENCY = Histogram("fy_agent_service_run_duration_seconds", "Agent run latency", ["provider"])

MAX_AUDIO_BYTES = 20 * 1024 * 1024


class _JsonFormatter(logging.Formatter):
    def format(self, record: logging.LogRecord) -> str:
        payload: dict[str, Any] = {
            "time": self.formatTime(record, "%Y-%m-%dT%H:%M:%S%z"),
            "level": record.levelname.lower(),
            "logger": record.name,
            "msg": record.getMessage(),
        }
        for key in ("run_id", "tenant_id", "tool", "provider", "duration_ms", "status"):
            value = getattr(record, key, None)
            if value is not None:
                payload[key] = value
        if record.exc_info:
            payload["error"] = self.formatException(record.exc_info)
        return json.dumps(payload, ensure_ascii=False)


def configure_logging(level: str = "INFO") -> None:
    handler = logging.StreamHandler(sys.stdout)
    handler.setFormatter(_JsonFormatter())
    root = logging.getLogger()
    root.handlers[:] = [handler]
    root.setLevel(level.upper())
    logging.getLogger("uvicorn.access").disabled = True


def _error(status: int, code: str, message: str) -> JSONResponse:
    return JSONResponse(status_code=status, content={"ok": False, "error": {"code": code, "message": message}})


def create_app(
    settings: Settings | None = None,
    provider: LLMProvider | None = None,
    stt: STTProvider | None = None,
) -> FastAPI:
    settings = settings or Settings.from_env()
    settings.validate()
    provider = provider or build_provider(settings)
    stt = stt or build_stt(settings)
    orchestrator = AgentOrchestrator(settings, provider)

    app = FastAPI(title="ForoushYar Agent", version="1.0.0", docs_url=None, redoc_url=None, openapi_url=None)
    app.state.settings = settings
    app.state.provider = provider
    app.state.stt = stt
    app.state.orchestrator = orchestrator

    @app.middleware("http")
    async def internal_auth(request: Request, call_next):
        path = request.url.path
        if path.startswith("/v1/"):
            supplied = request.headers.get("x-internal-token", "")
            if not supplied or not hmac.compare_digest(supplied, settings.internal_api_token):
                return _error(401, "unauthorized", "invalid internal token")
        started = time.perf_counter()
        response = await call_next(request)
        if path.startswith("/v1/"):
            duration_ms = int((time.perf_counter() - started) * 1000)
            log.info(
                "%s %s -> %s",
                request.method,
                path,
                response.status_code,
                extra={"status": response.status_code, "duration_ms": duration_ms},
            )
        return response

    @app.get("/healthz")
    def healthz() -> dict[str, str]:
        return {"status": "ok", "service": "agent"}

    @app.get("/readyz")
    def readyz() -> dict[str, Any]:
        return {
            "status": "ok",
            "service": "agent",
            "provider": provider.name,
            "model": provider.model,
            "stt": stt.name,
        }

    @app.get("/metrics")
    def metrics() -> Response:
        return Response(content=generate_latest(), media_type=CONTENT_TYPE_LATEST)

    @app.post("/v1/agent/run", response_model=RunResponse)
    def agent_run(req: RunRequest) -> Any:
        tool_client = ToolClient(settings.core_base_url, req.tool_token, timeout=settings.tool_timeout_seconds)
        started = time.perf_counter()
        try:
            result = orchestrator.run(req, tool_client)
        except Exception:  # pragma: no cover - defensive
            RUNS_TOTAL.labels(provider=provider.name, outcome="error").inc()
            log.exception("agent run crashed", extra={"run_id": req.run_id, "tenant_id": req.tenant_id})
            return _error(500, "agent_error", "internal agent error")
        finally:
            tool_client.close()
        RUN_LATENCY.labels(provider=provider.name).observe(time.perf_counter() - started)
        # LLM provider errors are not retried: the orchestrator hands off and
        # returns a normal 200 response with handoff=true.
        if any(d.action == "llm_error" for d in result.decisions):
            outcome = "llm_error"
            log.warning(
                "llm provider failed; conversation handed off",
                extra={"run_id": req.run_id, "tenant_id": req.tenant_id, "provider": provider.name},
            )
        elif result.handoff:
            outcome = "handoff"
        else:
            outcome = "replied"
        RUNS_TOTAL.labels(provider=provider.name, outcome=outcome).inc()
        for tc in result.tool_calls:
            TOOL_CALLS_TOTAL.labels(tool=tc.name, ok="true" if tc.ok else "false").inc()
        for v in result.guard_violations:
            GUARD_VIOLATIONS_TOTAL.labels(rule=v.rule).inc()
        log.info(
            "run finished: handoff=%s tools=%d violations=%d",
            result.handoff,
            len(result.tool_calls),
            len(result.guard_violations),
            extra={"run_id": req.run_id, "tenant_id": req.tenant_id, "provider": provider.name},
        )
        return result

    @app.post("/v1/stt/transcribe", response_model=STTResponse)
    async def stt_transcribe(file: UploadFile = File(...)) -> Any:
        audio = await file.read(MAX_AUDIO_BYTES + 1)
        if not audio:
            return _error(400, "empty_audio", "audio file is empty")
        if len(audio) > MAX_AUDIO_BYTES:
            return _error(413, "audio_too_large", "audio file exceeds 20MB")
        try:
            text = stt.transcribe(file.filename or "voice.ogg", audio, file.content_type or "audio/ogg")
        except STTNotConfigured:
            STT_TOTAL.labels(provider=stt.name, outcome="not_configured").inc()
            return _error(503, "stt_not_configured", "speech-to-text is not configured")
        except STTError as exc:
            STT_TOTAL.labels(provider=stt.name, outcome="error").inc()
            log.warning("stt failed: %s", exc, extra={"provider": stt.name})
            return _error(502, "stt_failed", "speech-to-text failed")
        STT_TOTAL.labels(provider=stt.name, outcome="ok").inc()
        return STTResponse(text=text, provider=stt.name)

    return app


configure_logging()
app = create_app()
