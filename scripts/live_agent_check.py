#!/usr/bin/env python3
"""Real-LLM check of the agent loop without Docker or a database.

Runs the real orchestrator (tool loop + reply guard) with the OpenAI-compatible
provider against the in-memory emulation of the core tool API
(agent/tests/fakes.py). Use it to verify that the configured model (e.g.
DeepSeek) answers a Persian price question through tool calling before the full
stack is up.

LLM settings are read from the environment, falling back to the repository
`.env` when a variable is not set. The container address
`host.docker.internal` is rewritten to `127.0.0.1` because this script runs on
the host.

Usage (from the repo root):  python scripts/live_agent_check.py
"""
from __future__ import annotations

import json
import os
import re
import sys
import time
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "agent"))

_DIGITS = str.maketrans("۰۱۲۳۴۵۶۷۸۹٠١٢٣٤٥٦٧٨٩", "01234567890123456789")


def load_dotenv(path: Path) -> None:
    """Fill os.environ from a simple KEY=VALUE .env without overriding real env."""
    if not path.is_file():
        return
    for raw in path.read_text(encoding="utf-8").splitlines():
        line = raw.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        key, value = line.split("=", 1)
        key, value = key.strip(), value.strip().strip('"').strip("'")
        if key and key not in os.environ:
            os.environ[key] = value


def normalize(text: str) -> str:
    t = str(text).translate(_DIGITS)
    t = re.sub(r"(?<=\d)[,٬،\s](?=\d)", "", t)
    return re.sub(r"\s+", " ", t)


def price_mentioned(reply: str, price_toman: int) -> bool:
    norm = normalize(reply)
    if str(price_toman) in norm:
        return True
    thousands = price_toman // 1000
    return price_toman % 1000 == 0 and re.search(rf"(?<!\d){thousands}\s*هزار", norm) is not None


def main() -> int:
    load_dotenv(ROOT / ".env")
    provider_name = (os.environ.get("LLM_PROVIDER") or "openai").strip().lower()
    if provider_name != "openai":
        print(f"live check needs LLM_PROVIDER=openai (got {provider_name!r}); set it in .env or the environment.")
        return 2
    base = (os.environ.get("LLM_BASE_URL") or "https://api.prod.adaptionlabs.ai/api/v1").replace("host.docker.internal", "127.0.0.1")
    os.environ["LLM_PROVIDER"] = "openai"
    os.environ["LLM_BASE_URL"] = base
    os.environ.setdefault("LLM_MODEL", "deepseek-v4.1-flash-1017")
    if not (os.environ.get("LLM_API_KEY") or "").strip():
        print("LLM_API_KEY is not set; add your provider key to .env.")
        return 2
    os.environ.setdefault("INTERNAL_API_TOKEN", "live-check")
    os.environ.setdefault("APP_ENV", "development")

    from app.config import Settings
    from app.guard import check_reply
    from app.orchestrator import MAX_REQUEST_BYTES, AgentOrchestrator, payload_bytes
    from app.providers import OpenAICompatibleProvider
    from app.schemas import AgentSettings, RunRequest
    from tests.fakes import CATALOG, FakeCore

    settings = Settings.from_env()
    settings.validate()
    product = next(i for i in CATALOG if i["kind"] == "product" and i["stock"] > 0)
    question = os.environ.get("LIVE_QUESTION") or f"سلام، قیمت {product['name']} چنده؟"
    print(f"[live-agent] model={settings.llm_model} base={base} compact={settings.compact_requests}")
    print(f"[live-agent] question: {question}")

    class MeasuringProvider:
        """Records the size and tool names of every request sent to the LLM."""

        name = "openai"
        model = settings.llm_model

        def __init__(self, inner):
            self.inner = inner
            self.requests = []

        def complete(self, messages, tools):
            self.requests.append(
                {"bytes": payload_bytes(messages, tools), "tools": [t["function"]["name"] for t in tools]}
            )
            return self.inner.complete(messages, tools)

    core = FakeCore(discount_cap=10)
    inner = OpenAICompatibleProvider(settings)
    provider = MeasuringProvider(inner)
    orchestrator = AgentOrchestrator(settings, provider)
    req = RunRequest(
        run_id="live-check", tenant_id="live-tenant", conversation_id="live-conversation", message_id="live-message",
        channel="web", text=question, history=[],
        settings=AgentSettings(business_name="کلینیک آرام", tone="friendly", discount_cap_percent=10),
        tool_token="live-check",
    )
    started = time.time()
    try:
        resp = orchestrator.run(req, core)
    finally:
        inner.close()
    elapsed = round(time.time() - started, 1)

    tools = [tc.name for tc in resp.tool_calls]
    final_rules = sorted({v.rule for v in check_reply(resp.reply, core.history)})
    quoted = price_mentioned(resp.reply, int(product["price_toman"]))
    used_catalog_tool = "search_catalog" in tools or "get_catalog_item" in tools
    max_bytes = max((r["bytes"] for r in provider.requests), default=0)
    record = {
        "recorded_at": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "provider": resp.provider,
        "model": resp.model,
        "compact_requests": settings.compact_requests,
        "question": question,
        "reply": resp.reply,
        "handoff": resp.handoff,
        "tools_called": tools,
        "llm_requests": provider.requests,
        "max_request_bytes": max_bytes,
        "request_budget_bytes": MAX_REQUEST_BYTES if settings.compact_requests else None,
        "expected_price_toman": product["price_toman"],
        "expected_price_label": product["price_label"],
        "price_mentioned_in_reply": quoted,
        "guard_violations": [v.rule for v in resp.guard_violations],
        "final_reply_violations": final_rules,
        "latency_seconds": elapsed,
        "passed": False,
    }
    print(
        f"[live-agent] tools={tools} handoff={resp.handoff} guard={record['guard_violations']} "
        f"requests={[r['bytes'] for r in provider.requests]} latency={elapsed}s"
    )
    print(f"[live-agent] reply: {resp.reply}")

    ok = True
    if not used_catalog_tool:
        print("[live-agent] FAIL: the model did not read the catalog through a tool")
        ok = False
    if not quoted:
        print(f"[live-agent] FAIL: reply does not quote the catalog price {product['price_label']}")
        ok = False
    if final_rules or resp.handoff:
        print(f"[live-agent] FAIL: reply was blocked or handed off (final={final_rules}, handoff={resp.handoff})")
        ok = False
    if settings.compact_requests and max_bytes > MAX_REQUEST_BYTES:
        print(f"[live-agent] FAIL: a compact-mode request was {max_bytes} bytes (budget {MAX_REQUEST_BYTES})")
        ok = False
    record["passed"] = ok
    out = Path(os.environ.get("LIVE_OUT") or ROOT / "live-agent-check-record.json")
    out.write_text(json.dumps(record, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(f"[live-agent] record written to {out}")
    print("LIVE AGENT CHECK OK" if ok else "LIVE AGENT CHECK FAILED")
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())
