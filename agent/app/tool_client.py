"""HTTP client for the core's scoped internal tool API."""
from __future__ import annotations

import logging
from typing import Any

import httpx

from .tool_specs import ALLOWED_ARGS, INT_ARGS, REQUIRED_ARGS, TOOL_NAMES, TOOL_ROUTES

log = logging.getLogger("foroushyar.tools")


class ToolClient:
    """Calls the Go core with the per-run scoped tool token.

    `call` never raises for transport or API errors: it returns the same
    envelope shape as the core (`{"ok": true, "data": ...}` or
    `{"ok": false, "error": {...}}`) so the orchestrator can fail closed.
    """

    def __init__(
        self,
        base_url: str,
        token: str,
        timeout: float = 15.0,
        http_client: httpx.Client | None = None,
    ) -> None:
        self.base_url = base_url.rstrip("/") + "/internal/tools"
        self.token = token
        self.timeout = timeout
        self._owns_client = http_client is None
        self._client = http_client or httpx.Client(timeout=timeout)

    def close(self) -> None:
        if self._owns_client:
            self._client.close()

    def _sanitize(self, name: str, arguments: dict[str, Any] | None) -> tuple[dict[str, Any], str | None]:
        arguments = arguments or {}
        if not isinstance(arguments, dict):
            return {}, "آرگومان‌های ابزار باید شیء JSON باشد"
        allowed = ALLOWED_ARGS.get(name, set())
        clean: dict[str, Any] = {}
        for key, value in arguments.items():
            if key not in allowed or value is None:
                continue
            if key in INT_ARGS:
                if isinstance(value, bool):
                    return {}, f"مقدار {key} نامعتبر است"
                if isinstance(value, str):
                    stripped = value.strip()
                    if not stripped.lstrip("-").isdigit():
                        return {}, f"مقدار {key} باید عدد صحیح باشد"
                    value = int(stripped)
                elif isinstance(value, float) and value.is_integer():
                    value = int(value)
                if not isinstance(value, int):
                    return {}, f"مقدار {key} باید عدد صحیح باشد"
            if isinstance(value, str):
                value = value.strip()
                # An empty optional string means "omitted" (models often send
                # {"order_id": ""} instead of leaving the field out).
                if value == "" and key not in REQUIRED_ARGS.get(name, set()):
                    continue
            clean[key] = value
        for req in REQUIRED_ARGS.get(name, set()):
            if req not in clean or (isinstance(clean[req], str) and clean[req] == ""):
                return {}, f"فیلد {req} الزامی است"
        return clean, None

    def call(self, name: str, arguments: dict[str, Any] | None = None) -> dict[str, Any]:
        if name not in TOOL_NAMES:
            return {"ok": False, "error": {"code": "unknown_tool", "message": f"ابزار ناشناخته: {name}"}}
        clean, err = self._sanitize(name, arguments)
        if err:
            return {"ok": False, "error": {"code": "bad_arguments", "message": err}}
        method, path = TOOL_ROUTES[name]
        url = self.base_url + path
        headers = {"Authorization": f"Bearer {self.token}"}
        try:
            if method == "GET":
                resp = self._client.request(method, url, headers=headers)
            else:
                resp = self._client.request(method, url, headers=headers, json=clean)
        except httpx.TimeoutException:
            log.warning("tool timeout", extra={"tool": name})
            return {"ok": False, "error": {"code": "tool_timeout", "message": "سرویس ابزار پاسخ نداد"}}
        except httpx.HTTPError as exc:
            log.warning("tool transport error: %s", exc.__class__.__name__, extra={"tool": name})
            return {"ok": False, "error": {"code": "tool_unavailable", "message": "سرویس ابزار در دسترس نیست"}}
        try:
            body = resp.json()
        except ValueError:
            return {"ok": False, "error": {"code": "tool_unavailable", "message": "پاسخ نامعتبر از سرویس ابزار"}}
        if not isinstance(body, dict):
            return {"ok": False, "error": {"code": "tool_unavailable", "message": "پاسخ نامعتبر از سرویس ابزار"}}
        events = body.get("events")
        if resp.status_code >= 400 or not body.get("ok"):
            err_obj = body.get("error")
            if not isinstance(err_obj, dict):
                err_obj = {"code": "tool_error", "message": "خطای ابزار"}
            err_obj.setdefault("code", "tool_error")
            err_obj.setdefault("message", "خطای ابزار")
            out: dict[str, Any] = {"ok": False, "error": err_obj}
        else:
            out = {"ok": True, "data": body.get("data", {})}
        # Core-side run events (domain events, tool_call, handoff) are buffered
        # by the core and returned with the tool response for the orchestrator
        # to place into the ordered run trace. They are stripped before the
        # envelope is shown to the LLM.
        if isinstance(events, list) and events:
            out["events"] = events
        return out

    def stream_events(self, events: list[dict[str, Any]]) -> int:
        """Stream incremental ordered run trace events to the core for live logs.

        Best effort: transport/API errors never fail the run because the worker
        persists the full ordered trace at finalize (idempotent by run seq).
        Returns the number of events stored (0 on failure).
        """
        if not events:
            return 0
        url = self.base_url + "/run-events"
        headers = {"Authorization": f"Bearer {self.token}"}
        try:
            resp = self._client.post(
                url, headers=headers, json={"events": events}, timeout=min(self.timeout, 5.0)
            )
        except httpx.TimeoutException:
            log.warning("run event stream timeout")
            return 0
        except httpx.HTTPError as exc:
            log.warning("run event stream transport error: %s", exc.__class__.__name__)
            return 0
        if resp.status_code >= 400:
            return 0
        try:
            body = resp.json()
        except ValueError:
            return 0
        if not isinstance(body, dict) or not body.get("ok"):
            return 0
        data = body.get("data")
        if isinstance(data, dict) and isinstance(data.get("stored"), int):
            return int(data["stored"])
        return len(events)
