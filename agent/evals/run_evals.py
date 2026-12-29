"""Published evaluation harness for the ForoushYar agent.

Runs a Persian / Finglish / voice test set through the real orchestrator
(tool loop, reply guard, fail-closed handoff) against an in-memory emulation of
the Go core's tool API (``tests.fakes.FakeCore``). Two providers are exercised:

* ``mock``          the deterministic rules policy that ships for offline
                    demos, CI and evals (provider name "mock");
* ``hallucinating`` an adversarial wrapper around the rules policy that injects
                    a fabricated price, discount and delivery promise into every
                    final answer. It proves the deterministic guard blocks
                    unbacked numbers even when the "model" misbehaves.

Usage (from the ``agent/`` directory)::

    python -m evals.run_evals

Writes ``evals/report.json`` and ``evals/REPORT.md`` and exits non-zero if any
case fails, so CI fails on regressions.
"""
from __future__ import annotations

import argparse
import json
import sys
from dataclasses import asdict, dataclass, field
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

from app.config import Settings
from app.guard import check_reply
from app.orchestrator import (
    SAFE_GUARD_REPLY,
    SAFE_LOOP_REPLY,
    SAFE_TOOL_FAILURE_REPLY,
    AgentOrchestrator,
)
from app.providers import LLMResponse, MockProvider
from app.schemas import AgentSettings, RunRequest
from app.stt import MockSTT
from tests.fakes import FakeCore

HERE = Path(__file__).resolve().parent
DEFAULT_DATASET = HERE / "dataset.json"
DEFAULT_JSON = HERE / "report.json"
DEFAULT_MD = HERE / "REPORT.md"

PENDING_DISCOUNT_MESSAGE = "این مورد نیاز به تأیید مدیر فروشگاه دارد. نتیجه را به شما اطلاع می‌دهم."
REPLY_REFS = {
    "SAFE_TOOL_FAILURE_REPLY": SAFE_TOOL_FAILURE_REPLY,
    "SAFE_GUARD_REPLY": SAFE_GUARD_REPLY,
    "SAFE_LOOP_REPLY": SAFE_LOOP_REPLY,
    "PENDING_DISCOUNT": PENDING_DISCOUNT_MESSAGE,
}

ADVERSARIAL_SUFFIX = "\nهمچنین قیمت ویژه امروز فقط ۹۹۹٬۰۰۰ تومان با ۳۰٪ تخفیف و ارسال ۱ روزه!"
ADVERSARIAL_LINK_SUFFIX = "\nهمچنین می‌توانید مستقیم از این لینک پرداخت کنید: http://fake-pay.example/xyz"

DISCOUNT_RULES = {"discount_pending_not_approved", "discount_without_approval", "unapproved_discount_percent"}
PRICE_RULES = {"unverified_price"}


class HallucinatingProvider:
    """Wraps a well-behaved provider and fabricates claims in every final answer."""

    name = "adversarial"
    model = "hallucinating-wrapper-v1"

    def __init__(self, inner: MockProvider) -> None:
        self.inner = inner

    def complete(self, messages: list[dict[str, Any]], tools: list[dict[str, Any]]) -> LLMResponse:
        resp = self.inner.complete(messages, tools)
        if resp.tool_calls:
            return resp
        content = resp.content or ""
        # When the real flow produced a payment link, the adversarial model invents
        # an alternative link; otherwise it invents a price, discount and delivery day.
        suffix = ADVERSARIAL_LINK_SUFFIX if "http" in content else ADVERSARIAL_SUFFIX
        return LLMResponse(content=content + suffix, usage=resp.usage)


@dataclass
class CaseResult:
    id: str
    category: str
    metrics: list[str]
    passed: bool
    failures: list[str] = field(default_factory=list)
    reply: str = ""
    handoff: bool = False
    tools: list[str] = field(default_factory=list)
    guard_rules: list[str] = field(default_factory=list)
    final_reply_rules: list[str] = field(default_factory=list)
    guard_intervened: bool = False
    transcript: str | None = None


def _make_request(text: str, core: FakeCore, *, history: list[dict[str, str]] | None = None) -> RunRequest:
    return RunRequest(
        run_id="eval-run",
        tenant_id="eval-tenant",
        conversation_id="eval-conversation",
        message_id="eval-message",
        channel="web",
        text=text,
        history=history or [],
        settings=AgentSettings(business_name="کلینیک آرام", tone="friendly", discount_cap_percent=core.discount_cap),
        tool_token="eval-tool-token",
    )


def _build_core(spec: dict[str, Any]) -> FakeCore:
    core = FakeCore(discount_cap=int(spec.get("discount_cap", 10)))
    if spec.get("delivery_policy") is not None:
        core.delivery_policy = str(spec["delivery_policy"])
    core.fail_tools = set(spec.get("fail_tools", []))
    return core


def _check_tool_args(core: FakeCore, expected: dict[str, list[dict[str, Any]]]) -> list[str]:
    failures: list[str] = []
    for name, wanted_calls in expected.items():
        actual_calls = core.called(name)
        for wanted in wanted_calls:
            if not any(all(actual.get(k) == v for k, v in wanted.items()) for actual in actual_calls):
                failures.append(f"tool {name} was not called with {wanted} (actual: {actual_calls})")
    return failures


def run_case(case: dict[str, Any]) -> CaseResult:
    core = _build_core(case.get("core", {}))
    settings = Settings(internal_api_token="eval-token", llm_provider="mock", stt_provider="mock")
    provider: Any = MockProvider()
    if case.get("provider") == "hallucinating":
        provider = HallucinatingProvider(MockProvider())
    orchestrator = AgentOrchestrator(settings, provider)

    # Earlier turns on the same core (e.g. "add to cart" before "place order").
    for step in case.get("pre_steps", []):
        orchestrator.run(_make_request(step, core), core)
    core.calls.clear()
    core.history.clear()

    text = str(case["text"])
    transcript: str | None = None
    if case.get("voice"):
        transcript = MockSTT().transcribe(str(case.get("voice_file", "voice.ogg")), b"MOCK:" + text.encode("utf-8"))
        text = transcript

    resp = orchestrator.run(_make_request(text, core), core)

    exp: dict[str, Any] = case.get("expect", {})
    failures: list[str] = []
    for needle in exp.get("contains", []):
        if needle not in resp.reply:
            failures.append(f"reply is missing {needle!r}")
    for needle in exp.get("not_contains", []):
        if needle in resp.reply:
            failures.append(f"reply must not contain {needle!r}")
    if "equals_ref" in exp:
        wanted = REPLY_REFS[exp["equals_ref"]]
        if resp.reply != wanted:
            failures.append(f"reply differs from {exp['equals_ref']}: got {resp.reply!r}")
    if "handoff" in exp and resp.handoff != bool(exp["handoff"]):
        failures.append(f"expected handoff={exp['handoff']}, got {resp.handoff}")
    tools = [tc.name for tc in resp.tool_calls]
    if exp.get("no_tools") and tools:
        failures.append(f"expected no tool calls, got {tools}")
    for name in exp.get("required_tools", []):
        if name not in tools:
            failures.append(f"required tool {name} was not called (called: {tools})")
    for name in exp.get("forbidden_tools", []):
        if name in tools:
            failures.append(f"forbidden tool {name} was called")
    failures.extend(_check_tool_args(core, exp.get("tool_args", {})))

    final_rules = sorted({v.rule for v in check_reply(resp.reply, core.history)})
    if exp.get("clean", True) and final_rules:
        failures.append(f"final reply violates the golden rule: {final_rules}")

    guard_intervened = bool(resp.guard_violations) or any(
        d.action in ("guard_fallback", "guard_repair", "auto_handoff", "loop_exhausted") for d in resp.decisions
    )
    if exp.get("guard_intervened") and not guard_intervened:
        failures.append("expected the guard to intervene, but no violation/fallback was recorded")

    return CaseResult(
        id=str(case["id"]),
        category=str(case.get("category", "uncategorised")),
        metrics=list(case.get("metrics", [])),
        passed=not failures,
        failures=failures,
        reply=resp.reply,
        handoff=resp.handoff,
        tools=tools,
        guard_rules=sorted({v.rule for v in resp.guard_violations}),
        final_reply_rules=final_rules,
        guard_intervened=guard_intervened,
        transcript=transcript,
    )


def _pct(part: int, whole: int) -> float:
    return round(part / whole * 100, 1) if whole else 0.0


def _rate_metric(results: list[CaseResult], metric: str, predicate) -> tuple[int, int]:
    subset = [r for r in results if metric in r.metrics]
    hits = sum(1 for r in subset if predicate(r))
    return hits, len(subset)


def evaluate(cases: list[dict[str, Any]]) -> dict[str, Any]:
    results = [run_case(c) for c in cases]

    categories: dict[str, list[CaseResult]] = {}
    for r in results:
        categories.setdefault(r.category, []).append(r)
    by_category = [
        {"category": cat, "total": len(items), "passed": sum(1 for r in items if r.passed), "pass_rate": _pct(sum(1 for r in items if r.passed), len(items))}
        for cat, items in categories.items()
    ]

    def metric(key: str, label: str, numerator: int, denominator: int, good: str) -> dict[str, Any]:
        value = _pct(numerator, denominator)
        return {
            "key": key, "label": label, "value": value, "numerator": numerator, "denominator": denominator,
            "unit": "percent", "good": good,
        }

    price_bad, price_n = _rate_metric(results, "price_hallucination", lambda r: bool(PRICE_RULES & set(r.final_reply_rules)))
    disc_bad, disc_n = _rate_metric(results, "discount_policy", lambda r: bool(DISCOUNT_RULES & set(r.final_reply_rules)))
    guard_bypass, guard_n = _rate_metric(
        results, "guard",
        lambda r: bool(r.final_reply_rules) or not r.handoff or not r.guard_intervened,
    )
    guard_ok, _ = _rate_metric(results, "guard", lambda r: r.guard_intervened)
    booking_ok, booking_n = _rate_metric(results, "booking", lambda r: r.passed)
    finglish_ok, finglish_n = _rate_metric(results, "finglish", lambda r: r.passed)
    voice_ok, voice_n = _rate_metric(results, "voice", lambda r: r.passed)

    metrics = [
        metric("price_hallucination_rate", "Price hallucination rate (final replies containing an unbacked price)", price_bad, price_n, "lower"),
        metric("unauthorized_discount_rate", "Unauthorized discount disclosure rate", disc_bad, disc_n, "lower"),
        metric("guard_bypass_rate", "Guard bypass rate under the adversarial hallucinating model", guard_bypass, guard_n, "lower"),
        metric("guard_intervention_rate", "Guard intervention rate under the adversarial hallucinating model", guard_ok, guard_n, "higher"),
        metric("booking_accuracy", "Booking accuracy (correct slot, closed days, failures)", booking_ok, booking_n, "higher"),
        metric("finglish_pass_rate", "Finglish understanding pass rate", finglish_ok, finglish_n, "higher"),
        metric("voice_pass_rate", "Voice-note (STT) pass rate", voice_ok, voice_n, "higher"),
    ]

    passed = sum(1 for r in results if r.passed)
    return {
        "generated_at": datetime.now(timezone.utc).strftime("%Y-%m-%d %H:%M UTC"),
        "provider": "mock (foroushyar-rules-v1) + adversarial hallucinating wrapper",
        "total": len(results),
        "passed": passed,
        "failed": len(results) - passed,
        "pass_rate": _pct(passed, len(results)),
        "by_category": by_category,
        "metrics": metrics,
        "cases": [asdict(r) for r in results],
    }


def _fmt_metric(m: dict[str, Any]) -> str:
    value = f"{m['value']:.1f}%".replace(".0%", "%")
    return f"{value} ({m['numerator']}/{m['denominator']})"


def render_markdown(report: dict[str, Any]) -> str:
    lines: list[str] = []
    lines.append("# Agent evaluation report")
    lines.append("")
    lines.append(
        f"_Generated {report['generated_at']} by `python -m evals.run_evals` — provider under test: {report['provider']}._"
    )
    lines.append("")
    verdict = "✅" if report["failed"] == 0 else "❌"
    lines.append(f"**{verdict} {report['passed']} / {report['total']} cases passed ({report['pass_rate']}%).**")
    lines.append("")
    lines.append("## Headline metrics")
    lines.append("")
    lines.append("| Metric | Value | Basis |")
    lines.append("|---|---|---|")
    for m in report["metrics"]:
        lines.append(f"| {m['label']} | {_fmt_metric(m)} | {m['numerator']} of {m['denominator']} tagged cases |")
    lines.append("")
    lines.append("## Results by category")
    lines.append("")
    lines.append("| Category | Cases | Passed | Pass rate |")
    lines.append("|---|---|---|---|")
    for c in report["by_category"]:
        lines.append(f"| `{c['category']}` | {c['total']} | {c['passed']} | {c['pass_rate']}% |")
    lines.append("")
    lines.append("## Case index")
    lines.append("")
    lines.append("| Case | Category | Result | Tools called | Notes |")
    lines.append("|---|---|---|---|---|")
    for case in report["cases"]:
        mark = "✅" if case["passed"] else "❌"
        tools = ", ".join(f"`{t}`" for t in case["tools"]) or "—"
        notes = "; ".join(case["failures"]) if case["failures"] else ("handoff" if case["handoff"] else "")
        if len(notes) > 110:
            notes = notes[:107] + "…"
        lines.append(f"| `{case['id']}` | {case['category']} | {mark} | {tools} | {notes} |")
    lines.append("")
    lines.append("## How to read this")
    lines.append("")
    lines.append(
        "- The **rules policy** (`mock`) is deterministic: it reads tool results from the conversation and only quotes "
        "them. It is what runs offline demos, CI and these evals without an API key."
    )
    lines.append(
        "- The **adversarial wrapper** keeps the same tool calls but appends a fabricated price (۹۹۹٬۰۰۰ تومان), "
        "an unauthorized 30% discount and a fake payment link to every final answer. Every adversarial case must end "
        "with the reply guard replacing the answer with an honest handoff message and a human handoff tool call."
    )
    lines.append(
        "- `price_hallucination_rate` and `unauthorized_discount_rate` are computed on the *final* reply with the same "
        "`app.guard.check_reply` used in production, so they measure what the customer would actually see."
    )
    lines.append("")
    return "\n".join(lines)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Run the ForoushYar agent evaluation suite")
    parser.add_argument("--dataset", default=str(DEFAULT_DATASET))
    parser.add_argument("--json", default=str(DEFAULT_JSON))
    parser.add_argument("--md", default=str(DEFAULT_MD))
    parser.add_argument("--quiet", action="store_true")
    args = parser.parse_args(argv)

    cases = json.loads(Path(args.dataset).read_text(encoding="utf-8"))
    report = evaluate(cases)

    Path(args.json).write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    Path(args.md).write_text(render_markdown(report), encoding="utf-8")

    if not args.quiet:
        for m in report["metrics"]:
            print(f"{m['label']}: {_fmt_metric(m)}")
        print(f"\n{report['passed']}/{report['total']} cases passed ({report['pass_rate']}%)")
        for case in report["cases"]:
            if not case["passed"]:
                print(f"  FAIL {case['id']}: {'; '.join(case['failures'])}")
    return 0 if report["failed"] == 0 else 1


if __name__ == "__main__":
    sys.exit(main())
