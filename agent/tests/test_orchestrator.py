import pytest

from app.config import Settings
from app.orchestrator import (
    SAFE_GUARD_REPLY,
    SAFE_LOOP_REPLY,
    SAFE_TOOL_FAILURE_REPLY,
    AgentOrchestrator,
    AgentUnavailable,
    build_system_prompt,
)
from app.providers import ProviderError
from app.schemas import AgentSettings, RunRequest
from tests.fakes import FakeCore, ScriptedProvider, call, final


def make_req(text="سلام", cap=10):
    return RunRequest(
        run_id="run_1",
        tenant_id="t1",
        conversation_id="c1",
        message_id="m1",
        channel="web",
        text=text,
        history=[],
        settings=AgentSettings(business_name="کلینیک آرام", discount_cap_percent=cap),
        tool_token="tool-token",
    )


def make_orch(settings, provider, **overrides):
    return AgentOrchestrator(settings, provider, **overrides)


def decision_actions(resp):
    return [d.action for d in resp.decisions]


def test_verified_reply_passes_guard(settings):
    core = FakeCore()
    provider = ScriptedProvider(
        [
            call("search_catalog", query="کرم آبرسان", limit=3),
            final("کرم آبرسان صورت: ۲۸۵٬۰۰۰ تومان — ۱۲ عدد موجود است."),
        ]
    )
    resp = make_orch(settings, provider).run(make_req("قیمت کرم آبرسان چنده؟"), core)
    assert resp.reply == "کرم آبرسان صورت: ۲۸۵٬۰۰۰ تومان — ۱۲ عدد موجود است."
    assert resp.handoff is False
    assert resp.guard_violations == []
    assert resp.tool_calls[0].name == "search_catalog" and resp.tool_calls[0].ok is True
    assert decision_actions(resp) == ["tool_call"]
    assert core.called("search_catalog") == [{"query": "کرم آبرسان", "limit": 3}]


def test_tool_failure_fails_closed_even_if_model_keeps_talking(settings):
    core = FakeCore()
    core.fail_tools = {"search_catalog"}
    provider = ScriptedProvider(
        [
            call("search_catalog", query="کرم"),
            final("قیمت این محصول ۲۸۵٬۰۰۰ تومان است."),  # ignored: fail closed
        ]
    )
    resp = make_orch(settings, provider).run(make_req("قیمت کرم چنده؟"), core)
    assert resp.reply == SAFE_TOOL_FAILURE_REPLY
    assert resp.handoff is True
    assert "۲۸۵" not in resp.reply
    handoffs = core.called("handoff_to_human")
    assert len(handoffs) == 1
    assert "search_catalog" in handoffs[0]["reason"]
    assert "auto_handoff" in decision_actions(resp)


def test_tool_failure_does_not_double_handoff_when_model_already_did(settings):
    core = FakeCore()
    core.fail_tools = {"search_catalog"}
    provider = ScriptedProvider(
        [
            call("search_catalog", query="کرم"),
            call("handoff_to_human", reason="خطای ابزار", summary="مشتری قیمت کرم آبرسان را پرسید"),
            final("متأسفانه الان نمی‌توانم این اطلاعات را با اطمینان بررسی کنم."),
        ]
    )
    resp = make_orch(settings, provider).run(make_req("قیمت کرم چنده؟"), core)
    assert resp.handoff is True
    assert resp.reply == SAFE_TOOL_FAILURE_REPLY
    assert len(core.called("handoff_to_human")) == 1
    assert "auto_handoff" not in decision_actions(resp)


def test_hallucinated_price_is_blocked_and_escalated(settings):
    core = FakeCore()
    provider = ScriptedProvider([final("قیمت این محصول ۲۸۵٬۰۰۰ تومان است.")], name="mock", model="rules")
    resp = make_orch(settings, provider).run(make_req("قیمت کرم چنده؟"), core)
    assert resp.reply == SAFE_GUARD_REPLY
    assert resp.handoff is True
    assert [v.rule for v in resp.guard_violations] == ["unverified_price"]
    assert "guard_fallback" in decision_actions(resp)
    assert "auto_handoff" in decision_actions(resp)
    assert len(core.called("handoff_to_human")) == 1
    assert "unverified_price" in core.called("handoff_to_human")[0]["reason"]


def test_llm_reply_is_repaired_once(settings):
    core = FakeCore()
    good = "متأسفانه نمی‌توانم این اطلاعات را با اطمینان اعلام کنم. همکارم بررسی می‌کند و پاسخ می‌دهد."
    provider = ScriptedProvider([final("قیمت این محصول ۹۹۹٬۰۰۰ تومان است."), final(good)])
    resp = make_orch(settings, provider).run(make_req("قیمت کرم چنده؟"), core)
    assert resp.reply == good
    assert resp.handoff is False
    assert resp.guard_violations == []
    assert "guard_repair" in decision_actions(resp)
    assert "guard_fallback" not in decision_actions(resp)
    assert core.called("handoff_to_human") == []
    # The repair request carried the violation details back to the model.
    repair_messages = provider.calls[1]
    assert any("unverified_price" in str(m.get("content", "")) for m in repair_messages)


def test_llm_that_fails_repair_is_replaced_with_safe_handoff(settings):
    core = FakeCore()
    provider = ScriptedProvider(
        [final("قیمت این محصول ۹۹۹٬۰۰۰ تومان است."), final("تخفیف ویژه: ۹۹۹٬۰۰۰ تومان فقط امشب!")]
    )
    resp = make_orch(settings, provider).run(make_req("قیمت کرم چنده؟"), core)
    assert resp.reply == SAFE_GUARD_REPLY
    assert resp.handoff is True
    assert "guard_repair" in decision_actions(resp)
    assert "guard_fallback" in decision_actions(resp)
    assert len(core.called("handoff_to_human")) == 1


def test_tool_loop_budget_exhaustion_escalates(settings):
    settings.max_tool_rounds = 2
    core = FakeCore()
    provider = ScriptedProvider([call("get_business_info")])
    resp = make_orch(settings, provider).run(make_req("سلام"), core)
    assert resp.reply == SAFE_LOOP_REPLY
    assert resp.handoff is True
    assert "loop_exhausted" in decision_actions(resp)
    assert len(core.called("handoff_to_human")) == 1


def test_tool_call_budget_exhaustion_escalates(settings):
    settings.max_tool_calls = 1
    core = FakeCore()
    provider = ScriptedProvider([call("get_business_info"), call("get_cart"), final("باشه")])
    resp = make_orch(settings, provider).run(make_req("سلام"), core)
    assert resp.reply == SAFE_TOOL_FAILURE_REPLY
    assert resp.handoff is True
    blocked = [t for t in resp.tool_calls if t.name == "get_cart"]
    assert blocked and blocked[0].ok is False and blocked[0].error.startswith("tool_budget_exhausted")


def test_empty_model_reply_escalates(settings):
    core = FakeCore()
    provider = ScriptedProvider([final("   ")])
    resp = make_orch(settings, provider).run(make_req("سلام"), core)
    assert resp.reply == SAFE_LOOP_REPLY
    assert resp.handoff is True
    assert core.called("handoff_to_human")[0]["reason"] == "empty_model_reply"


def test_provider_failure_raises_agent_unavailable(settings):
    provider = ScriptedProvider([ProviderError("llm returned HTTP 503")])
    with pytest.raises(AgentUnavailable):
        make_orch(settings, provider).run(make_req("سلام"), FakeCore())


def test_custom_guard_can_be_injected(settings):
    from app.schemas import GuardViolation

    core = FakeCore()
    provider = ScriptedProvider([final("سلام")])
    orch = make_orch(settings, provider, guard_fn=lambda reply, records: [GuardViolation(rule="custom", detail="x")])
    resp = orch.run(make_req("سلام"), core)
    assert resp.reply == SAFE_GUARD_REPLY
    assert resp.handoff is True


def test_system_prompt_states_the_golden_rule_and_settings():
    prompt = build_system_prompt(make_req(), now=None)
    assert "کلینیک آرام" in prompt
    assert "هرگز نقض نکن" in prompt
    assert "۱۰٪" in prompt
    assert "request_discount" in prompt
    assert "handoff_to_human" in prompt
