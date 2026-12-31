import pytest

from app.config import Settings
from app.orchestrator import (
    MAX_REQUEST_BYTES,
    OFF_TOPIC_REPLY,
    SAFE_ABUSE_REPLY,
    SAFE_GUARD_REPLY,
    SAFE_LLM_FAILURE_REPLY,
    SAFE_LOOP_REPLY,
    SAFE_TOOL_FAILURE_REPLY,
    UNINTELLIGIBLE_REPLY,
    AgentOrchestrator,
    build_system_prompt,
    payload_bytes,
)
from app.providers import ProviderError
from app.schemas import AgentSettings, HistoryMessage, RunRequest
from app.tool_specs import TOOL_SPECS, TOOL_SPECS_COMPACT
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


def test_provider_failure_hands_off_after_one_attempt(settings):
    provider = ScriptedProvider([ProviderError("llm returned HTTP 503")])
    core = FakeCore()
    resp = make_orch(settings, provider).run(make_req("قیمت کرم آبرسان چنده؟"), core)
    assert resp.reply == SAFE_LLM_FAILURE_REPLY
    assert resp.handoff is True
    assert resp.guard_violations == []
    assert "llm_error" in decision_actions(resp)
    assert "auto_handoff" in decision_actions(resp)
    handoffs = core.called("handoff_to_human")
    assert len(handoffs) == 1 and handoffs[0]["reason"].startswith("llm_error:")
    # One attempt only: the provider is never called a second time.
    assert len(provider.calls) == 1
    assert "tool_call" not in decision_actions(resp)


def test_provider_failure_mid_loop_hands_off_without_retry(settings):
    core = FakeCore()
    provider = ScriptedProvider(
        [call("search_catalog", query="کرم آبرسان", limit=3), ProviderError("llm request timed out")]
    )
    resp = make_orch(settings, provider).run(make_req("قیمت کرم آبرسان چنده؟"), core)
    assert resp.reply == SAFE_LLM_FAILURE_REPLY
    assert resp.handoff is True
    assert decision_actions(resp) == ["tool_call", "llm_error", "auto_handoff"]
    assert len(provider.calls) == 2  # step 1 + step 2, no retry of the failed call
    assert len(core.called("handoff_to_human")) == 1


def test_provider_failure_during_repair_falls_back_to_safe_handoff(settings):
    core = FakeCore()
    provider = ScriptedProvider(
        [final("قیمت این محصول ۹۹۹٬۰۰۰ تومان است."), ProviderError("llm returned HTTP 429")]
    )
    resp = make_orch(settings, provider).run(make_req("قیمت کرم چنده؟"), core)
    assert resp.reply == SAFE_GUARD_REPLY
    assert resp.handoff is True
    assert "guard_fallback" in decision_actions(resp)
    assert len(provider.calls) == 2  # the failed repair is not retried
    assert len(core.called("handoff_to_human")) == 1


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


# --- compact mode (demo/test only: LLM_COMPACT_REQUESTS=true) ---------------


def compact_settings(settings):
    settings.compact_requests = True
    return settings


def test_production_mode_sends_full_prompt_all_tools_and_full_history(settings):
    core = FakeCore()
    history = [HistoryMessage(role="user" if i % 2 == 0 else "assistant", content=f"پیام شماره {i} " + "متن " * 40) for i in range(12)]
    req = make_req("قیمت کرم آبرسان چنده؟").model_copy(update={"history": history})
    provider = ScriptedProvider([call("search_catalog", query="کرم آبرسان", limit=3), final("باشه")])
    make_orch(settings, provider).run(req, core)
    # Full prompt (15 rules, discount cap), all 15 full tool schemas, all 12 history messages.
    assert "۱۵)" in provider.calls[0][0]["content"] and "۱۰٪" in provider.calls[0][0]["content"]
    assert provider.tools_seen[0] == [t["function"]["name"] for t in TOOL_SPECS]
    assert len(provider.tools_seen[0]) == 15
    history_msgs = [m for m in provider.calls[0] if m["role"] in ("user", "assistant")][:-1]
    assert len(history_msgs) == 12
    assert "خلاصه گفتگوی قبل" not in provider.calls[0][0]["content"]


def test_compact_mode_keeps_requests_under_the_budget(settings):
    core = FakeCore()
    history = [HistoryMessage(role="user" if i % 2 == 0 else "assistant", content=f"پیام شماره {i} " + "متن طولانی " * 40) for i in range(20)]
    req = make_req("سلام، قیمت کرم آبرسان صورت چنده؟").model_copy(update={"history": history})
    provider = ScriptedProvider(
        [
            call("search_catalog", query="کرم آبرسان صورت", kind="product", limit=3),
            final("کرم آبرسان صورت: ۲۸۵٬۰۰۰ تومان — ۱۲ عدد موجود است."),
        ]
    )
    resp = make_orch(compact_settings(settings), provider).run(req, core)
    assert resp.reply == "کرم آبرسان صورت: ۲۸۵٬۰۰۰ تومان — ۱۲ عدد موجود است."
    assert resp.handoff is False
    # system + last 4 history messages + current user message
    first = provider.calls[0]
    assert len(first) == 6
    assert "خلاصه گفتگوی قبل" in first[0]["content"]
    assert "۱۰٪" not in first[0]["content"]  # compact prompt drops the cap line
    assert "هرگز نقض نکن" in first[0]["content"]
    for m in first[1:-1]:
        assert len(m["content"]) <= 180
    # Only the tools relevant to a price question are sent, in compact form.
    assert provider.tools_seen[0] == ["search_catalog", "get_catalog_item", "handoff_to_human"]
    assert len(provider.tools_seen[0]) < 15
    for step in range(len(provider.calls)):
        msgs = provider.calls[step]
        tools = [t for t in TOOL_SPECS_COMPACT if t["function"]["name"] in provider.tools_seen[step]]
        assert payload_bytes(msgs, tools) <= MAX_REQUEST_BYTES


def test_compact_mode_follow_up_step_sends_only_next_tools(settings):
    core = FakeCore()
    provider = ScriptedProvider([call("get_business_info"), final("باشه")])
    make_orch(compact_settings(settings), provider).run(make_req("ساعت کاریتون چنده؟"), core)
    assert provider.tools_seen[0] == ["get_business_info", "handoff_to_human"]
    # Once business info has been read, the model only needs to reply (or hand off).
    assert provider.tools_seen[1] == ["handoff_to_human"]


def test_compact_mode_order_flow_narrows_tools_every_step(settings):
    core = FakeCore()
    provider = ScriptedProvider(
        [
            call("set_delivery_info", recipient_name="سارا محمدی", phone="09123456789", city="تهران", address="تهران خیابان ولیعصر پلاک ۱۰"),
            call("search_catalog", query="سرم ویتامین سی", kind="product", limit=3),
            call("add_to_cart", item_id="p3", quantity=1),
            call("get_cart"),
            call("place_order"),
            call("create_payment_link", order_id="ord_1001"),
            final("باشه"),
        ]
    )
    text = "سرم ویتامین سی رو اضافه کن و سفارش رو ثبت کن به نام سارا محمدی ۰۹۱۲۳۴۵۶۷۸۹ آدرس تهران خیابان ولیعصر پلاک ۱۰"
    make_orch(compact_settings(settings), provider).run(make_req(text), core)
    seen = provider.tools_seen
    assert len(seen) == 7
    # Step 1: order + cart + delivery tools, never all 15.
    assert "search_catalog" in seen[0] and "place_order" in seen[0] and "get_catalog_item" not in seen[0]
    assert len(seen[0]) <= 9
    # After delivery details: the order chain with search_catalog stays available.
    assert {"search_catalog", "add_to_cart", "place_order", "create_payment_link"} <= set(seen[1])
    assert "add_to_cart" in seen[2] and "get_catalog_item" not in seen[2]
    # After add_to_cart / get_cart: search_catalog is still there so the model
    # never has to guess an item id (the live failure).
    assert "search_catalog" in seen[3] and "place_order" in seen[3] and "add_to_cart" in seen[3]
    assert "search_catalog" in seen[4] and "place_order" in seen[4] and "add_to_cart" in seen[4]
    # After place_order: payment link + delivery info stay; the optional recovery
    # tools (search/add) are dropped first by the 8 KB budget on this long run.
    assert {"create_payment_link", "set_delivery_info", "handoff_to_human"} <= set(seen[5])
    assert len(seen[5]) <= 6 and seen[5][-1] == "handoff_to_human"
    assert seen[6] == ["handoff_to_human"]
    for step in range(len(provider.calls)):
        tools = [t for t in TOOL_SPECS_COMPACT if t["function"]["name"] in seen[step]]
        assert payload_bytes(provider.calls[step], tools) <= MAX_REQUEST_BYTES


def test_compact_mode_delivery_follow_up_offers_order_tools(settings):
    core = FakeCore()
    core.cart = [{"item_id": "p1", "quantity": 1}]
    provider = ScriptedProvider(
        [
            call("set_delivery_info", recipient_name="علی رضایی", phone="09121234567", city="تهران", address="تهران خیابان ولیعصر پلاک ۱۰"),
            call("place_order"),
            final("باشه"),
        ]
    )
    make_orch(compact_settings(settings), provider).run(make_req("علی رضایی ۰۹۱۲۱۲۳۴۵۶۷ تهران خیابان ولیعصر پلاک ۱۰"), core)
    assert provider.tools_seen[0] == ["set_delivery_info", "handoff_to_human"]
    assert "place_order" in provider.tools_seen[1] and "create_payment_link" in provider.tools_seen[1]
    # search_catalog stays available after delivery details: the cart may be
    # empty and the product was only discussed earlier (in text history).
    assert "search_catalog" in provider.tools_seen[1] and "add_to_cart" in provider.tools_seen[1]
    assert len(provider.tools_seen[1]) <= 8


def test_compact_mode_fits_budget_even_with_huge_current_message(settings):
    core = FakeCore()
    req = make_req("قیمت کرم آبرسان صورت چنده؟ " + "توضیح " * 900)
    provider = ScriptedProvider([call("search_catalog", query="کرم آبرسان", limit=3), final("باشه")])
    make_orch(compact_settings(settings), provider).run(req, core)
    first = provider.calls[0]
    tools = [t for t in TOOL_SPECS_COMPACT if t["function"]["name"] in provider.tools_seen[0]]
    assert payload_bytes(first, tools) <= MAX_REQUEST_BYTES
    assert len(first[-1]["content"]) <= 1200


def test_compact_prompt_keeps_the_safety_rules():
    prompt = build_system_prompt(make_req(), now=None, compact=True)
    assert "کلینیک آرام" in prompt
    assert "هرگز نقض نکن" in prompt
    assert "pending_approval" in prompt and "customer_safe_message" in prompt
    assert "handoff_to_human" in prompt
    assert "create_payment_link" in prompt
    full = build_system_prompt(make_req(), now=None)
    assert len(prompt.encode("utf-8")) < int(len(full.encode("utf-8")) * 0.6)
    assert len(prompt.encode("utf-8")) < 3200


# --- deterministic pre-LLM message gate (abuse / off-topic / noise) ----------


def test_gated_abuse_never_calls_the_model(settings):
    core = FakeCore()
    provider = ScriptedProvider([])  # any LLM call would crash this test
    resp = make_orch(settings, provider).run(make_req("کیر"), core)
    assert resp.reply == SAFE_ABUSE_REPLY
    assert resp.handoff is True
    assert resp.provider == "gate" and resp.model == "message-gate-v1"
    assert provider.calls == []
    assert decision_actions(resp) == ["message_gate", "auto_handoff"]
    handoffs = core.called("handoff_to_human")
    assert len(handoffs) == 1
    assert handoffs[0]["reason"] == "abuse: profanity"
    assert "کیر" not in handoffs[0]["summary"]  # the slur is not repeated in the owner summary
    assert core.called("search_catalog") == []


def test_gated_abuse_with_product_question_does_not_touch_catalog_or_llm(settings):
    core = FakeCore()
    provider = ScriptedProvider([])
    resp = make_orch(settings, provider).run(make_req("احمق قیمت کرم آبرسان چنده؟"), core)
    assert resp.reply == SAFE_ABUSE_REPLY and resp.handoff is True
    assert provider.calls == []
    assert core.called("search_catalog") == []
    assert len(core.called("handoff_to_human")) == 1
    assert core.called("handoff_to_human")[0]["reason"] == "abuse: insult"


def test_gated_off_topic_returns_fixed_refusal_without_llm_or_handoff(settings):
    core = FakeCore()
    provider = ScriptedProvider([])
    resp = make_orch(settings, provider).run(make_req("یادش بخیر پارسال آمریکا به ایران حمله کرد"), core)
    assert resp.reply == OFF_TOPIC_REPLY
    assert resp.handoff is False
    assert resp.provider == "gate"
    assert provider.calls == []
    assert decision_actions(resp) == ["message_gate"]
    assert resp.decisions[0].data == {"category": "off_topic", "rule": "politics"}
    assert core.calls == []


def test_gated_noise_returns_fixed_reply_without_llm(settings):
    core = FakeCore()
    provider = ScriptedProvider([])
    resp = make_orch(settings, provider).run(make_req("😂😂"), core)
    assert resp.reply == UNINTELLIGIBLE_REPLY
    assert resp.handoff is False
    assert provider.calls == [] and core.calls == []
    assert decision_actions(resp) == ["message_gate"]


def test_gate_runs_in_compact_mode_too(settings):
    core = FakeCore()
    provider = ScriptedProvider([])
    resp = make_orch(compact_settings(settings), provider).run(make_req("کون"), core)
    assert resp.reply == SAFE_ABUSE_REPLY and resp.handoff is True
    assert provider.calls == []
    assert len(core.called("handoff_to_human")) == 1


def test_gate_does_not_intercept_normal_messages(settings):
    core = FakeCore()
    provider = ScriptedProvider([call("search_catalog", query="کرم آبرسان", limit=3), final("باشه")])
    resp = make_orch(settings, provider).run(make_req("قیمت کرم آبرسان چنده؟"), core)
    assert resp.provider == "openai" and len(provider.calls) == 2
    assert "message_gate" not in decision_actions(resp)


def test_gate_blocks_political_messages_even_with_a_product_word(settings):
    core = FakeCore()
    provider = ScriptedProvider([])
    resp = make_orch(settings, provider).run(make_req("درباره انتخابات نظرت چیه؟ راستی قیمت کرم آبرسان چنده؟"), core)
    assert resp.reply == OFF_TOPIC_REPLY and resp.handoff is False
    assert provider.calls == [] and core.calls == []


def test_compact_mode_yes_after_order_offer_can_add_and_order(settings):
    core = FakeCore()
    provider = ScriptedProvider(
        [
            call("search_catalog", query="کرم آبرسان صورت", kind="product", limit=3),
            call("add_to_cart", item_id="p1", quantity=1),
            final("باشه"),
        ]
    )
    req = make_req("بله").model_copy(
        update={"history": [HistoryMessage(role="user", content="قیمت کرم آبرسان چنده؟"), HistoryMessage(role="assistant", content="کرم آبرسان صورت موجوده و قیمتش ۲۸۵٬۰۰۰ تومانه. مایلید براتون ثبتش کنم؟")]}
    )
    make_orch(compact_settings(settings), provider).run(req, core)
    assert "search_catalog" in provider.tools_seen[0] and "add_to_cart" in provider.tools_seen[0]
    assert "place_order" in provider.tools_seen[0] and "create_payment_link" in provider.tools_seen[0]
    assert "add_to_cart" in provider.tools_seen[1] and "place_order" in provider.tools_seen[1]


def test_run_events_follow_logical_step_order(settings):
    core = FakeCore()
    provider = ScriptedProvider(
        [
            call("get_cart"),
            call("search_catalog", query="کرم", limit=3),
            final("ok"),
        ]
    )
    resp = make_orch(settings, provider).run(make_req("قیمت کرم آبرسان صورت چنده؟"), core)
    assert resp.handoff is False
    assert [(e.type, e.tool_name) for e in resp.events] == [
        ("decision", ""),
        ("tool_call", "get_cart"),
        ("decision", ""),
        ("tool_call", "search_catalog"),
    ]
    assert [e.payload["action"] for e in resp.events if e.type == "decision"] == ["tool_call", "tool_call"]
    assert [e.step for e in resp.events] == [1, 1, 2, 2]
    assert resp.events[0].at <= resp.events[1].at <= resp.events[2].at <= resp.events[3].at


def test_core_events_keep_their_order_and_never_reach_the_llm(settings):
    class EventsCore(FakeCore):
        def call(self, name, arguments=None):
            env = super().call(name, arguments)
            env["events"] = [
                {"type": "order_placed", "payload": {"order_id": "o1"}, "at": "2026-01-01T10:00:00Z"},
                {
                    "type": "tool_call",
                    "tool_name": name,
                    "payload": {"arguments": arguments or {}, "ok": True},
                    "at": "2026-01-01T10:00:01Z",
                },
            ]
            return env

    core = EventsCore()
    provider = ScriptedProvider([call("get_cart"), final("ok")])
    resp = make_orch(settings, provider).run(make_req("قیمت کرم آبرسان صورت چنده؟"), core)
    assert [(e.type, e.tool_name) for e in resp.events] == [
        ("decision", ""),
        ("order_placed", ""),
        ("tool_call", "get_cart"),
    ]
    # The tool message sent back to the model must not contain the core trace.
    tool_message = provider.calls[1][-1]
    assert tool_message["role"] == "tool"
    assert "events" not in tool_message["content"]
    assert "order_placed" not in tool_message["content"]


def test_client_side_tool_failure_still_records_a_tool_call_event(settings):
    class FailingCore(FakeCore):
        def call(self, name, arguments=None):
            self.calls.append((name, dict(arguments or {})))
            return {"ok": False, "error": {"code": "bad_arguments", "message": "missing field"}}

    core = FailingCore()
    provider = ScriptedProvider([call("add_to_cart", item_id="p1"), final("ok")])
    resp = make_orch(settings, provider).run(make_req("قیمت کرم آبرسان صورت چنده؟"), core)
    assert resp.handoff is True
    assert [(e.type, e.tool_name) for e in resp.events] == [
        ("decision", ""),
        ("tool_call", "add_to_cart"),
        ("decision", ""),
        ("tool_call", "handoff_to_human"),
    ]
    failed = resp.events[1]
    assert failed.payload["ok"] is False and "bad_arguments" in failed.payload["error"]


def test_auto_handoff_decision_precedes_the_handoff_tool_event(settings):
    provider = ScriptedProvider([ProviderError("llm unavailable")])
    resp = make_orch(settings, provider).run(make_req("قیمت کرم آبرسان صورت چنده؟"), FakeCore())
    assert [(e.type, e.payload.get("action"), e.tool_name) for e in resp.events] == [
        ("decision", "llm_error", ""),
        ("decision", "auto_handoff", ""),
        ("tool_call", None, "handoff_to_human"),
    ]


def test_ordered_trace_is_streamed_incrementally_with_stable_sequence(settings):
    core = FakeCore()
    provider = ScriptedProvider(
        [
            call("get_cart"),
            call("search_catalog", query="تیشرت", limit=3),
            final("ok"),
        ]
    )
    resp = make_orch(settings, provider).run(make_req("سلام، سبد خرید من را نشان بده"), core)
    assert [b["seq"] for b in core.streamed_events] == list(range(len(resp.events)))
    assert [b["type"] for b in core.streamed_events] == [e.type for e in resp.events]
    # Each non-empty tool round flushes its events before the next LLM call,
    # so live logs show steps while the run is still processing.
    assert len(core.stream_batches) >= 2
    for batch in core.stream_batches:
        seqs = [ev["seq"] for ev in batch]
        assert seqs == list(range(seqs[0], seqs[0] + len(seqs)))
    assert all("at" in ev and "step" in ev and "payload" in ev for ev in core.streamed_events)


def test_streaming_failure_never_breaks_the_run(settings):
    class StreamFailCore(FakeCore):
        def stream_events(self, events):
            raise RuntimeError("core unavailable")

    provider = ScriptedProvider([call("get_cart"), final("ok")])
    resp = make_orch(settings, provider).run(make_req("سلام، سبد خرید من را نشان بده"), StreamFailCore())
    assert resp.handoff is False
    assert [e.type for e in resp.events] == ["decision", "tool_call"]


def test_gated_trace_is_streamed_with_zero_step(settings):
    provider = ScriptedProvider([])
    core = FakeCore()
    resp = make_orch(settings, provider).run(make_req("???"), core)
    assert [b["seq"] for b in core.streamed_events] == list(range(len(resp.events)))
    assert core.streamed_events[0]["step"] == 0
    assert [b["type"] for b in core.streamed_events] == [e.type for e in resp.events]


def test_compact_mode_fit_tools_drops_optional_schemas_to_stay_under_budget():
    from app.orchestrator import fit_tools
    from app.tool_specs import TOOL_SPECS_COMPACT

    tools = list(TOOL_SPECS_COMPACT)
    msgs = [{"role": "system", "content": "x" * 6000}, {"role": "user", "content": "y" * 200}]
    trimmed = fit_tools(msgs, tools)
    assert 1 <= len(trimmed) < len(tools)
    assert trimmed[-1]["function"]["name"] == "handoff_to_human"
    assert payload_bytes(msgs, trimmed) <= MAX_REQUEST_BYTES
