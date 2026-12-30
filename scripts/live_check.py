#!/usr/bin/env python3
"""Live-demo check against a running ForoushYar stack with a real LLM.

Sends one Persian price question through the public web chat, waits for the
agent's reply (a slow provider such as Muse can take 15-120 s per model call,
so the wait is generous), and verifies that:

1. the reply quotes the product's real catalog price — the expected price is
   read from the owner catalog API, never hard-coded;
2. the agent run behind it is completed and its event log shows a
   ``search_catalog`` tool call, i.e. the number came from tools, not memory.

The conversation, reply, tool calls, latency and provider/model are written to
a JSON record (default: ./live-check-record.json).

Environment:
  LIVE_BASE_URL   core base URL (default http://127.0.0.1:8080)
  LIVE_WEB_KEY    web-chat public key (default web_demo_foroushyar)
  LIVE_EMAIL      owner email (default demo@foroushyar.ir)
  LIVE_PASSWORD   owner password (falls back to DEMO_OWNER_PASSWORD)
  LIVE_PRODUCT    product name in the demo catalog (default کرم آبرسان صورت نایسین)
  LIVE_QUESTION   the message to send (default asks for that product's price)
  LIVE_TIMEOUT    seconds to wait for the agent reply (default 600)
  LIVE_WAIT       seconds to wait for /readyz (default 120)
  LIVE_OUT        path of the JSON record (default ./live-check-record.json)
"""
from __future__ import annotations

import json
import os
import re
import sys
import time
import urllib.error
import urllib.request
import uuid
from datetime import datetime, timezone
from pathlib import Path

BASE = os.environ.get("LIVE_BASE_URL", "http://127.0.0.1:8080").rstrip("/")
WEB_KEY = os.environ.get("LIVE_WEB_KEY", "web_demo_foroushyar")
EMAIL = os.environ.get("LIVE_EMAIL", "demo@foroushyar.ir")
PASSWORD = os.environ.get("LIVE_PASSWORD") or os.environ.get("DEMO_OWNER_PASSWORD", "")
PRODUCT = os.environ.get("LIVE_PRODUCT", "کرم آبرسان صورت نایسین")
QUESTION = os.environ.get("LIVE_QUESTION", f"سلام، قیمت {PRODUCT} چنده؟")
REPLY_TIMEOUT = float(os.environ.get("LIVE_TIMEOUT", "600"))
STACK_WAIT = float(os.environ.get("LIVE_WAIT", "120"))
OUT = Path(os.environ.get("LIVE_OUT", "live-check-record.json"))

_DIGITS = str.maketrans("۰۱۲۳۴۵۶۷۸۹٠١٢٣٤٥٦٧٨٩", "01234567890123456789")


class CheckFailure(Exception):
    pass


def log(message: str) -> None:
    print(f"[live] {message}", flush=True)


def require(condition: bool, message: str) -> None:
    if not condition:
        raise CheckFailure(message)


def normalize(text: str) -> str:
    """Digits to ASCII and thousands separators removed, so ۳۲۰٬۰۰۰ == 320,000 == 320000."""
    t = str(text).translate(_DIGITS)
    t = re.sub(r"(?<=\d)[,٬،\s](?=\d)", "", t)
    return re.sub(r"\s+", " ", t)


def price_mentioned(reply: str, price_toman: int) -> bool:
    norm = normalize(reply)
    if str(price_toman) in norm:
        return True
    thousands = price_toman // 1000
    if price_toman % 1000 == 0 and re.search(rf"(?<!\d){thousands}\s*هزار", norm):
        return True
    return False


def http(method: str, path: str, body: dict | None = None, token: str | None = None, timeout: float = 20.0):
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
        raise CheckFailure(f"{method} {path} -> HTTP {exc.code}: {detail}") from exc
    except (urllib.error.URLError, TimeoutError, ConnectionError) as exc:
        raise CheckFailure(f"{method} {path} -> {exc}") from exc


def wait_for_stack(timeout: float) -> None:
    deadline = time.time() + timeout
    last = ""
    while time.time() < deadline:
        try:
            status, body = http("GET", "/readyz", timeout=3)
            if status == 200 and body.get("status") in ("ready", "ok"):
                return
            last = f"status={status} body={body}"
        except CheckFailure as exc:
            last = str(exc)
        time.sleep(2)
    raise CheckFailure(f"stack did not become ready within {timeout:.0f}s (last: {last})")


def main() -> int:
    require(bool(PASSWORD), "LIVE_PASSWORD (or DEMO_OWNER_PASSWORD) must be set to the owner's password")
    wait_for_stack(STACK_WAIT)
    log(f"stack ready at {BASE}")

    # Owner login and the real catalog price (never hard-coded in this script).
    _, auth = http("POST", "/api/auth/login", {"email": EMAIL, "password": PASSWORD})
    token = auth.get("token") or ""
    require(bool(token), "owner login returned no token")
    _, catalog = http("GET", "/api/catalog", token=token)
    product = next((i for i in (catalog.get("items") or []) if i.get("name") == PRODUCT), None)
    require(product is not None, f"product {PRODUCT!r} not found in the demo catalog")
    price_toman = int(product["price_toman"])
    log(f"catalog: {PRODUCT} = {product.get('price_label')} ({price_toman} toman)")

    # One Persian price question through the public web chat.
    session = "sess-live-" + uuid.uuid4().hex[:12]
    sent_at = time.time()
    status, sent = http("POST", f"/api/public/webchat/{WEB_KEY}/messages", {
        "session_id": session,
        "text": QUESTION,
        "client_message_id": "live-" + uuid.uuid4().hex[:16],
    }, timeout=30)
    require(status == 202, f"web-chat send returned HTTP {status}: {sent}")
    conversation_id = sent.get("conversation_id") or ""
    require(bool(conversation_id), f"web-chat send returned no conversation_id: {sent}")
    log(f"sent: {QUESTION!r} (conversation {conversation_id[:8]}, queued={sent.get('queued')})")

    # Wait for the agent reply. A real model can take minutes; poll patiently.
    deadline = time.time() + REPLY_TIMEOUT
    reply_msg: dict | None = None
    last_note = ""
    while time.time() < deadline:
        try:
            _, body = http("GET", f"/api/public/webchat/{WEB_KEY}/messages?session_id={session}&after=0", timeout=15)
            agent_msgs = [m for m in (body.get("messages") or []) if m.get("sender") == "agent"]
            if agent_msgs:
                reply_msg = agent_msgs[-1]
                break
            last_note = f"no agent reply yet (status={body.get('status')})"
        except CheckFailure as exc:
            last_note = str(exc)
        time.sleep(3)
    if reply_msg is None:
        raise CheckFailure(f"no agent reply within {REPLY_TIMEOUT:.0f}s ({last_note})")
    latency = round(time.time() - sent_at, 1)
    reply = reply_msg.get("content") or ""
    log(f"reply after {latency}s:\n  {reply}")

    # The run behind the reply must be completed and must have used the catalog tool.
    _, runs_body = http("GET", f"/api/agent-runs?conversation_id={conversation_id}", token=token)
    runs = runs_body.get("runs") or []
    completed = [r for r in runs if r.get("status") == "completed"]
    require(bool(completed), f"no completed agent run for the conversation (statuses: {[r.get('status') for r in runs]})")
    run = completed[0]
    _, detail = http("GET", f"/api/agent-runs/{run['id']}", token=token)
    tools = sorted({e.get("tool_name") for e in (detail.get("events") or []) if e.get("type") == "tool_call" and e.get("tool_name")})
    log(f"run {run['id'][:8]}: provider={run.get('provider')} model={run.get('model')} tools={tools}")

    record = {
        "recorded_at": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "base_url": BASE,
        "conversation_id": conversation_id,
        "question": QUESTION,
        "reply": reply,
        "product": {"name": PRODUCT, "price_toman": price_toman, "price_label": product.get("price_label")},
        "price_mentioned_in_reply": price_mentioned(reply, price_toman),
        "tools_called": tools,
        "run": {"id": run["id"], "status": run.get("status"), "provider": run.get("provider"), "model": run.get("model")},
        "latency_seconds": latency,
        "passed": False,
    }
    OUT.write_text(json.dumps(record, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    log(f"record written to {OUT}")

    require(price_mentioned(reply, price_toman), f"reply does not quote the catalog price {product.get('price_label')}: {reply!r}")
    require(
        "search_catalog" in tools or "get_catalog_item" in tools,
        f"the run did not read the catalog through tools (tools: {tools})",
    )
    record["passed"] = True
    OUT.write_text(json.dumps(record, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print("LIVE CHECK OK")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except CheckFailure as failure:
        print(f"LIVE CHECK FAILED: {failure}", file=sys.stderr)
        sys.exit(1)
