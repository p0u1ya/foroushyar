#!/usr/bin/env python3
"""End-to-end smoke test for a running ForoushYar stack.

Drives one real conversation through the whole pipeline — public web chat →
Redis queue → worker → Python agent service → internal tool API → reply
delivery — and checks what the demo owner sees in the panel API:

1. a price question gets an answer quoting the seeded price, and the agent run
   behind it is completed with a `search_catalog` tool call in its event log;
2. an above-cap discount request gets the safe pending message without the
   percentage, and a pending discount request appears for the owner.

Requires only the Python standard library. Run against a stack started with
`docker compose up -d` (demo seed enabled):

    python3 scripts/smoke.py

Environment overrides: SMOKE_BASE_URL, SMOKE_WEB_KEY, SMOKE_EMAIL,
SMOKE_PASSWORD, SMOKE_TIMEOUT, SMOKE_WAIT.
"""
from __future__ import annotations

import json
import os
import sys
import time
import urllib.error
import urllib.request
import uuid

BASE = os.environ.get("SMOKE_BASE_URL", "http://localhost:8080").rstrip("/")
WEB_KEY = os.environ.get("SMOKE_WEB_KEY", "web_demo_foroushyar")
EMAIL = os.environ.get("SMOKE_EMAIL", "demo@foroushyar.ir")
PASSWORD = os.environ.get("SMOKE_PASSWORD", "Demo1234!")
REPLY_TIMEOUT = float(os.environ.get("SMOKE_TIMEOUT", "90"))
STACK_WAIT = float(os.environ.get("SMOKE_WAIT", "120"))

SEEDED_PRODUCT = "کرم آبرسان صورت نایسین"
SEEDED_PRICE_LABEL = "۳۲۰٬۰۰۰ تومان"
ABOVE_CAP_PERCENT = 30  # demo tenant cap is 10%


class SmokeFailure(Exception):
    pass


def log(message: str) -> None:
    print(f"[smoke] {message}", flush=True)


def require(condition: bool, message: str) -> None:
    if not condition:
        raise SmokeFailure(message)


def http(method: str, path: str, body: dict | None = None, token: str | None = None, timeout: float = 20.0):
    """Return (status, parsed_json). Raises SmokeFailure on HTTP or transport errors."""
    data = json.dumps(body, ensure_ascii=False).encode("utf-8") if body is not None else None
    req = urllib.request.Request(BASE + path, data=data, method=method)
    if data is not None:
        req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", f"Bearer {token}")
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            raw = resp.read().decode("utf-8")
            return resp.status, (json.loads(raw) if raw.strip() else {})
    except urllib.error.HTTPError as exc:
        detail = exc.read().decode("utf-8", "replace")[:400]
        raise SmokeFailure(f"{method} {path} -> HTTP {exc.code}: {detail}") from exc
    except (urllib.error.URLError, TimeoutError, ConnectionError) as exc:
        raise SmokeFailure(f"{method} {path} -> {exc}") from exc


def wait_for_stack(timeout: float) -> None:
    deadline = time.time() + timeout
    last = ""
    while time.time() < deadline:
        try:
            # The core answers {"status": "ready"}, the agent {"status": "ok"}.
            status, body = http("GET", "/readyz", timeout=3)
            if status == 200 and body.get("status") in ("ready", "ok"):
                log(f"stack is ready at {BASE}")
                return
            last = f"status={status} body={body}"
        except SmokeFailure as exc:
            last = str(exc)
        time.sleep(2)
    raise SmokeFailure(f"stack did not become ready within {timeout:.0f}s (last: {last})")


def send_message(session: str, text: str) -> dict:
    status, body = http("POST", f"/api/public/webchat/{WEB_KEY}/messages", {
        "session_id": session,
        "text": text,
        "client_message_id": "smoke-" + uuid.uuid4().hex[:16],
    })
    require(status == 202, f"web-chat send returned HTTP {status}: {body}")
    require(body.get("queued") is True, f"message was not queued for the agent: {body}")
    return body


def wait_for_agent_reply(session: str, after_seq: int, timeout: float) -> dict:
    deadline = time.time() + timeout
    last = ""
    while time.time() < deadline:
        try:
            _, body = http("GET", f"/api/public/webchat/{WEB_KEY}/messages?session_id={session}&after={after_seq}")
            agent_messages = [m for m in (body.get("messages") or []) if m.get("sender") == "agent"]
            if agent_messages:
                return agent_messages[-1]
            last = f"no agent message yet (status={body.get('status')})"
        except SmokeFailure as exc:
            last = str(exc)
        time.sleep(1.5)
    raise SmokeFailure(f"no agent reply within {timeout:.0f}s ({last})")


def main() -> int:
    wait_for_stack(STACK_WAIT)
    session = "sess-smoke-" + uuid.uuid4().hex[:12]

    # --- turn 1: price question must be answered from tool data ------------
    sent = send_message(session, f"سلام، قیمت {SEEDED_PRODUCT} چنده؟")
    conversation_id = sent.get("conversation_id") or ""
    require(bool(conversation_id), f"web-chat send returned no conversation_id: {sent}")
    reply = wait_for_agent_reply(session, 0, REPLY_TIMEOUT)
    text = reply.get("content") or ""
    require(SEEDED_PRICE_LABEL in text, f"reply does not quote the seeded price {SEEDED_PRICE_LABEL!r}: {text!r}")
    require("کرم آبرسان" in text, f"reply does not name the product: {text!r}")
    log("turn 1: agent answered the price question from the catalog")

    # --- the owner sees a completed run with the tool call logged -----------
    _, auth = http("POST", "/api/auth/login", {"email": EMAIL, "password": PASSWORD})
    token = auth.get("token") or ""
    require(bool(token), "demo owner login returned no token")
    _, runs_body = http("GET", f"/api/agent-runs?conversation_id={conversation_id}", token=token)
    runs = runs_body.get("runs") or []
    require(bool(runs), "no agent run was recorded for the smoke conversation")
    completed = [r for r in runs if r.get("status") == "completed"]
    require(bool(completed), f"no completed agent run (statuses: {[r.get('status') for r in runs]})")
    run_id = completed[0]["id"]
    _, detail = http("GET", f"/api/agent-runs/{run_id}", token=token)
    tool_names = sorted({e.get("tool_name") for e in (detail.get("events") or []) if e.get("type") == "tool_call"})
    require("search_catalog" in tool_names, f"search_catalog tool call is missing from the run events (got {tool_names})")
    log(f"turn 1: run {run_id[:8]} completed with tool calls {tool_names}")

    # --- turn 2: above-cap discount stays pending and undisclosed -----------
    send_message(session, f"تخفیف {ABOVE_CAP_PERCENT} درصد می‌خوام")
    reply2 = wait_for_agent_reply(session, int(reply.get("seq") or 0), REPLY_TIMEOUT)
    text2 = reply2.get("content") or ""
    require("تأیید مدیر فروشگاه" in text2, f"expected the safe pending-discount message, got {text2!r}")
    require("تخفیف" not in text2, f"pending discount must not be mentioned to the customer: {text2!r}")
    require("۳۰" not in text2 and "30" not in text2, f"pending discount percentage leaked to the customer: {text2!r}")

    _, pending_body = http("GET", "/api/discount-requests?status=pending", token=token)
    mine = [d for d in (pending_body.get("requests") or []) if d.get("conversation_id") == conversation_id]
    require(bool(mine), "no pending discount request was created for the smoke conversation")
    require(
        int(mine[0].get("requested_percent") or 0) == ABOVE_CAP_PERCENT,
        f"pending request has requested_percent={mine[0].get('requested_percent')}, want {ABOVE_CAP_PERCENT}",
    )
    log("turn 2: above-cap discount is pending for the owner and was not disclosed")

    print("SMOKE OK")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except SmokeFailure as failure:
        print(f"SMOKE FAILED: {failure}", file=sys.stderr)
        sys.exit(1)
