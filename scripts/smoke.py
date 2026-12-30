#!/usr/bin/env python3
"""End-to-end smoke test for a running ForoushYar stack.

Drives one real conversation through the whole pipeline — public web chat →
Redis queue → worker → Python agent service → internal tool API → reply
delivery — and checks what the demo owner sees in the panel API:

1. a price question gets an answer quoting the seeded price, and the agent run
   behind it is completed with a `search_catalog` tool call in its event log;
2. an above-cap discount request gets the safe pending message without the
   percentage, and a pending discount request appears for the owner;
3. a product order is refused until delivery details are given, then placed
   with a payment link, the stock is reserved, and the owner cancelling the
   unpaid order returns the stock.

Requires only the Python standard library. Run against a stack started with
`docker compose up -d` (demo seed enabled):

    python3 scripts/smoke.py

Environment overrides: SMOKE_BASE_URL, SMOKE_WEB_KEY, SMOKE_EMAIL,
SMOKE_PASSWORD (or DEMO_OWNER_PASSWORD), SMOKE_TIMEOUT, SMOKE_WAIT.
This script expects the deterministic `mock` LLM (it asserts exact reply
strings); for a real model use scripts/live_check.py instead.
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
# No built-in default: the demo owner's password is chosen by the operator
# (DEMO_OWNER_PASSWORD in .env). SMOKE_PASSWORD overrides it for the check.
PASSWORD = os.environ.get("SMOKE_PASSWORD") or os.environ.get("DEMO_OWNER_PASSWORD", "")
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
    require(
        bool(PASSWORD),
        "SMOKE_PASSWORD (or DEMO_OWNER_PASSWORD) must be set to the demo owner's password",
    )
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

    # --- turns 3-6: cart -> delivery details -> order -> payment link --------
    def catalog_stock(product_name: str) -> int:
        _, body = http("GET", "/api/catalog", token=token)
        for item in body.get("items") or []:
            if item.get("name") == product_name:
                stock = item.get("stock")
                require(isinstance(stock, int), f"catalog item {product_name!r} has no stock: {item}")
                return stock
        raise SmokeFailure(f"catalog item {product_name!r} not found")

    def agent_turn(after_seq: int, text: str) -> tuple[str, int]:
        send_message(session, text)
        msg = wait_for_agent_reply(session, after_seq, REPLY_TIMEOUT)
        return msg.get("content") or "", int(msg.get("seq") or after_seq)

    stock_before = catalog_stock(SEEDED_PRODUCT)
    seq = int(reply2.get("seq") or 0)

    text3, seq = agent_turn(seq, f"{SEEDED_PRODUCT} رو اضافه کن به سبد")
    require("به سبد خرید اضافه شد" in text3, f"add-to-cart reply unexpected: {text3!r}")
    log("turn 3: product added to the cart")

    text4, seq = agent_turn(seq, "سفارش رو ثبت کن")
    require("نام گیرنده" in text4 and "آدرس" in text4, f"expected a request for delivery details, got {text4!r}")
    require("/pay/" not in text4, f"an order without delivery details must not produce a payment link: {text4!r}")
    log("turn 4: order refused until delivery details are given")

    text5, seq = agent_turn(seq, "به نام سارا محمدی ۰۹۱۲۳۴۵۶۷۸۹ آدرس تهران خیابان ولیعصر پلاک ۱۰")
    require("اطلاعات ارسال ثبت شد" in text5, f"delivery details were not saved: {text5!r}")
    log("turn 5: delivery details saved")

    text6, seq = agent_turn(seq, "سفارش رو ثبت کن")
    require("سفارش شما ثبت شد" in text6, f"order was not placed: {text6!r}")
    require("/pay/" in text6, f"order reply has no payment link: {text6!r}")
    log("turn 6: order placed and payment link created")

    # --- the owner sees the order, the stock is reserved, cancel returns it ---
    _, pending_orders = http("GET", "/api/orders?status=pending_payment", token=token)
    order = next((o for o in (pending_orders.get("orders") or []) if o.get("conversation_id") == conversation_id), None)
    require(order is not None, "the new order is missing from /api/orders?status=pending_payment")
    require(order.get("recipient_phone") == "09123456789", f"order phone was not normalised: {order.get('recipient_phone')!r}")
    require(order.get("recipient_name") == "سارا محمدی", f"order recipient unexpected: {order.get('recipient_name')!r}")
    require("ولیعصر" in (order.get("shipping_address") or ""), f"order address unexpected: {order.get('shipping_address')!r}")
    require(int(order.get("total_toman") or 0) == 320000, f"order total unexpected: {order.get('total_toman')}")
    require(catalog_stock(SEEDED_PRODUCT) == stock_before - 1, "stock was not reserved by the order")
    log(f"turn 6: order {str(order.get('id'))[:8]} visible to the owner, stock reserved")

    status, cancelled = http("POST", f"/api/orders/{order['id']}/cancel", token=token)
    require(status == 200 and (cancelled.get("order") or {}).get("status") == "cancelled", f"owner cancel failed: {cancelled}")
    require(catalog_stock(SEEDED_PRODUCT) == stock_before, "stock was not returned after cancelling the unpaid order")
    log("turn 6: owner cancelled the unpaid order and stock returned")

    print("SMOKE OK")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except SmokeFailure as failure:
        print(f"SMOKE FAILED: {failure}", file=sys.stderr)
        sys.exit(1)
