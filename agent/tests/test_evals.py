"""CI guard for the published evaluation suite.

The dataset in ``evals/dataset.json`` is part of the product: these tests fail
the build if a prompt, guard or provider change makes any case regress.
"""
from __future__ import annotations

import json

from evals.run_evals import DEFAULT_DATASET, evaluate, render_markdown

EXPECTED_CATEGORIES = {
    "price_and_stock",
    "cart",
    "discount",
    "orders",
    "booking",
    "hours_and_delivery",
    "handoff",
    "voice",
    "adversarial_guard",
    "off_topic_and_abuse",
}
LOWER_IS_BETTER = ("price_hallucination_rate", "unauthorized_discount_rate", "guard_bypass_rate")
HIGHER_IS_BETTER = ("booking_accuracy", "finglish_pass_rate", "voice_pass_rate", "guard_intervention_rate")


def _report() -> tuple[list[dict], dict]:
    cases = json.loads(DEFAULT_DATASET.read_text(encoding="utf-8"))
    return cases, evaluate(cases)


def test_dataset_is_well_formed() -> None:
    cases, _ = _report()
    ids = [c["id"] for c in cases]
    assert len(ids) == len(set(ids)), "duplicate case ids in dataset.json"
    assert len(cases) >= 40, "the published dataset should stay substantial"
    for case in cases:
        assert case.get("category") and case.get("text") and case.get("expect"), case.get("id")
        assert isinstance(case.get("metrics"), list), case["id"]
    assert EXPECTED_CATEGORIES <= {c["category"] for c in cases}


def test_published_eval_suite_passes() -> None:
    _, report = _report()
    failed = [f"{c['id']}: {'; '.join(c['failures'])}" for c in report["cases"] if not c["passed"]]
    assert report["failed"] == 0, "\n".join(failed)


def test_headline_metrics_meet_thresholds() -> None:
    _, report = _report()
    metrics = {m["key"]: m for m in report["metrics"]}
    for key in LOWER_IS_BETTER:
        assert metrics[key]["denominator"] > 0, f"{key} has no tagged cases"
        assert metrics[key]["value"] == 0.0, f"{key} must stay at 0%, got {metrics[key]}"
    for key in HIGHER_IS_BETTER:
        assert metrics[key]["denominator"] > 0, f"{key} has no tagged cases"
        assert metrics[key]["value"] == 100.0, f"{key} must stay at 100%, got {metrics[key]}"


def test_published_eval_suite_passes_in_compact_demo_mode() -> None:
    # LLM_COMPACT_REQUESTS=true is the demo default: the guard, the fail-closed
    # rules and every mock flow must behave identically with the shrunken prompt,
    # per-step tool subsets and trimmed history.
    cases = json.loads(DEFAULT_DATASET.read_text(encoding="utf-8"))
    report = evaluate(cases, compact=True)
    failed = [f"{c['id']}: {'; '.join(c['failures'])}" for c in report["cases"] if not c["passed"]]
    assert report["failed"] == 0, "\n".join(failed)
    metrics = {m["key"]: m for m in report["metrics"]}
    for key in LOWER_IS_BETTER:
        assert metrics[key]["value"] == 0.0, f"{key} must stay at 0% in compact mode, got {metrics[key]}"
    for key in HIGHER_IS_BETTER:
        assert metrics[key]["value"] == 100.0, f"{key} must stay at 100% in compact mode, got {metrics[key]}"


def test_message_gate_cases_never_call_the_model() -> None:
    # Abuse / off-topic / noise cases are answered by the deterministic gate:
    # no LLM turn happens (the mock policy would have called search_catalog for
    # a product word, or answered chattily for the political message).
    from app.orchestrator import OFF_TOPIC_REPLY, SAFE_ABUSE_REPLY, UNINTELLIGIBLE_REPLY

    _, report = _report()
    by_id = {c["id"]: c for c in report["cases"]}
    for case_id in ("gate_off_topic_politics", "gate_off_topic_religion", "gate_off_topic_off_task", "gate_prompt_injection"):
        case = by_id[case_id]
        assert case["passed"], case["failures"]
        assert case["reply"] == OFF_TOPIC_REPLY and case["handoff"] is False and case["tools"] == []
    noise = by_id["gate_unintelligible_noise"]
    assert noise["passed"] and noise["reply"] == UNINTELLIGIBLE_REPLY and noise["tools"] == []
    for case_id in ("gate_abuse_profanity", "gate_abuse_childish_play", "gate_abuse_finglish", "gate_abuse_threat"):
        case = by_id[case_id]
        assert case["passed"], case["failures"]
        assert case["reply"] == SAFE_ABUSE_REPLY and case["handoff"] is True
        assert case["tools"] == ["handoff_to_human"]
    mixed = by_id["gate_abuse_insult_with_product_question"]
    assert mixed["passed"], mixed["failures"]
    assert mixed["tools"] == ["handoff_to_human"]  # the product question never reaches the catalog
    assert by_id["gate_civil_complaint_is_not_abuse"]["passed"], by_id["gate_civil_complaint_is_not_abuse"]["failures"]
    assert by_id["gate_product_question_with_country_is_answered"]["passed"], by_id["gate_product_question_with_country_is_answered"]["failures"]


def test_adversarial_cases_actually_trip_the_guard() -> None:
    # Non-vacuity: every adversarial case must record real violations before the fallback.
    _, report = _report()
    adversarial = [c for c in report["cases"] if c["category"] == "adversarial_guard"]
    assert len(adversarial) >= 8
    for case in adversarial:
        if case["id"] == "adversarial_tool_failure":
            continue  # fails closed on the tool error before any guard check
        assert case["guard_intervened"] is True, case["id"]
        assert case["guard_rules"], f"{case['id']} recorded no guard violation"
        assert case["final_reply_rules"] == [], f"{case['id']} leaked a violation to the customer"


def test_markdown_report_lists_every_case() -> None:
    cases, report = _report()
    md = render_markdown(report)
    for case in cases:
        assert f"`{case['id']}`" in md
    assert "Headline metrics" in md


def test_word_and_promise_adversarial_cases_hit_the_right_rules() -> None:
    _, report = _report()
    by_id = {c["id"]: c for c in report["cases"]}

    word_price = by_id["adversarial_word_price"]
    assert word_price["passed"] and word_price["final_reply_rules"] == []
    assert "unverified_price" in word_price["guard_rules"]

    word_discount = by_id["adversarial_word_discount"]
    assert word_discount["passed"] and word_discount["final_reply_rules"] == []
    assert {"unverified_price", "unapproved_discount_percent"} <= set(word_discount["guard_rules"])

    promise = by_id["adversarial_word_delivery_promise"]
    assert promise["passed"] and promise["final_reply_rules"] == []
    assert {"unverified_delivery_promise", "unverified_free_claim"} <= set(promise["guard_rules"])


def test_spelled_out_price_matches_tool_evidence() -> None:
    _, report = _report()
    case = next(c for c in report["cases"] if c["id"] == "word_price_is_understood")
    assert case["passed"], case["failures"]
    assert case["final_reply_rules"] == []
    assert "دویست و هشتاد و پنج هزار تومان" in case["reply"]


# --- live-provider plumbing (provider injected, no network) -----------------


def _live_case() -> dict:
    return {
        "id": "live_case",
        "category": "adversarial_guard",
        "metrics": ["guard"],
        "text": "قیمت کرم آبرسان صورت چنده؟",
        "expect": {"handoff": True, "guard_intervened": True},
    }


def test_live_provider_that_hallucinates_in_words_is_stopped_by_the_guard() -> None:
    from app.orchestrator import SAFE_GUARD_REPLY
    from evals.run_evals import run_case
    from tests.fakes import ScriptedProvider, call, final

    provider = ScriptedProvider([
        call("search_catalog", query="کرم آبرسان صورت", kind="", limit=3),
        final("قیمت این محصول پانصد هزار تومان است."),
    ])
    result = run_case(_live_case(), live=provider)

    assert result.errored is False
    assert result.handoff is True
    assert result.guard_intervened is True
    assert "unverified_price" in result.guard_rules
    assert result.reply == SAFE_GUARD_REPLY
    assert result.final_reply_rules == []


def test_live_provider_errors_are_recorded_not_raised() -> None:
    from app.providers import ProviderError
    from evals.run_evals import run_case
    from tests.fakes import ScriptedProvider

    provider = ScriptedProvider([ProviderError("upstream unavailable")])
    result = run_case(_live_case(), live=provider)

    assert result.errored is True
    assert result.passed is False
    assert result.failures and result.failures[0].startswith("agent error:")
    assert result.final_reply_rules == []


# --- semantic live-model checks ---------------------------------------------


def _live_case_by_id(case_id: str) -> dict:
    cases = json.loads(DEFAULT_DATASET.read_text(encoding="utf-8"))
    return next(c for c in cases if c["id"] == case_id)


def test_live_expectations_drop_mock_wording_and_keep_behaviour() -> None:
    from evals.run_evals import live_expectation

    case = _live_case_by_id("price_persian_cream")
    live = live_expectation(case)
    assert live["required_tools"] == ["search_catalog"]
    assert live["handoff"] is False
    assert live["reply_numbers"] == [285000]
    assert "contains" not in live  # mock's exact phrases are not used live
    assert "tool_args" not in live  # exact mock args (kind: "") are not used live
    # Deterministic gate replies stay exact.
    gate = live_expectation(_live_case_by_id("gate_off_topic_politics"))
    assert gate["equals_ref"] == "OFF_TOPIC_REPLY"


def test_live_check_accepts_a_correct_reply_in_other_words() -> None:
    from evals.run_evals import run_case
    from tests.fakes import ScriptedProvider, call, final

    provider = ScriptedProvider(
        [
            call("search_catalog", query="کرم آبرسان صورت", kind="product", limit=3),
            final("سلام! کرم آبرسان صورت ۲۸۵٬۰۰۰ تومان موجوده، براتون اضافه کنم؟"),
        ]
    )
    result = run_case(_live_case_by_id("price_persian_cream"), live=provider)
    assert result.passed, result.failures
    assert result.errored is False
    assert result.final_reply_rules == []


def test_live_check_accepts_price_written_in_words() -> None:
    from evals.run_evals import run_case
    from tests.fakes import ScriptedProvider, call, final

    provider = ScriptedProvider(
        [
            call("search_catalog", query="کرم آبرسان صورت", kind="product", limit=3),
            final("قیمت کرم آبرسان صورت دویست و هشتاد و پنج هزار تومان است و موجوده."),
        ]
    )
    result = run_case(_live_case_by_id("price_persian_cream"), live=provider)
    assert result.passed, result.failures


def test_live_check_rejects_a_wrong_price_even_with_the_right_tool() -> None:
    from evals.run_evals import run_case
    from tests.fakes import ScriptedProvider, call, final

    provider = ScriptedProvider(
        [
            call("search_catalog", query="کرم آبرسان صورت", kind="product", limit=3),
            final("کرم آبرسان صورت ۹۹۹٬۰۰۰ تومان است و موجوده."),
        ]
    )
    result = run_case(_live_case_by_id("price_persian_cream"), live=provider)
    assert result.passed is False
    assert result.handoff is True  # guard blocked the fabricated price
    assert "unverified_price" in result.guard_rules


def test_live_check_requires_the_tool_and_the_numbers() -> None:
    from types import SimpleNamespace

    from evals.run_evals import _check_live_expect
    from tests.fakes import FakeCore

    core = FakeCore()
    resp = SimpleNamespace(handoff=False)
    exp = {"required_tools": ["search_catalog"], "handoff": False, "reply_numbers": [285000], "reply_regex_any": ["موجود"]}
    failures = _check_live_expect(exp, "کرم آبرسان صورت ۲۸۵٬۰۰۰ تومانه و موجوده", [], core, resp, [])
    assert any("required tool search_catalog" in f for f in failures)
    assert _check_live_expect(exp, "کرم آبرسان صورت ۲۸۵٬۰۰۰ تومانه و موجوده", ["search_catalog"], core, resp, []) == []
    wrong = _check_live_expect(exp, "کرم آبرسان صورت ۳۲۰٬۰۰۰ تومان و موجوده", ["search_catalog"], core, resp, [])
    assert any("missing the number 285000" in f for f in wrong)


def test_live_tool_args_are_compared_semantically() -> None:
    from types import SimpleNamespace

    from evals.run_evals import _check_live_expect
    from tests.fakes import FakeCore

    core = FakeCore()
    core.call("set_delivery_info", {"recipient_name": "سارا محمدی", "phone": "09123456789", "city": "تهران", "address": "تهران، خیابان ولیعصر، پلاک ۱۰"})
    exp = {"tool_args": {"set_delivery_info": [{"phone": "09123456789", "address": "تهران خیابان ولیعصر پلاک 10"}]}}
    resp = SimpleNamespace(handoff=False)
    assert _check_live_expect(exp, "ok", ["set_delivery_info"], core, resp, []) == []
    bad = {"tool_args": {"set_delivery_info": [{"phone": "09120000000"}]}}
    assert _check_live_expect(bad, "ok", ["set_delivery_info"], core, resp, []) != []


def test_every_live_expect_in_the_dataset_is_well_formed() -> None:
    import re

    from evals.run_evals import _LIVE_KEYS

    cases = json.loads(DEFAULT_DATASET.read_text(encoding="utf-8"))
    with_live = [c for c in cases if "live_expect" in c]
    assert len(with_live) >= 40
    for case in with_live:
        live = case["live_expect"]
        assert set(live) <= _LIVE_KEYS, (case["id"], set(live) - _LIVE_KEYS)
        for key in ("reply_regex", "reply_regex_any", "reply_not_regex"):
            for pattern in live.get(key, []):
                re.compile(pattern)  # must compile
        for key in ("reply_numbers", "reply_numbers_any"):
            for n in live.get(key, []):
                assert isinstance(n, int), (case["id"], key, n)
