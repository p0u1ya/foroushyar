import json

import httpx
import pytest

from app.config import Settings
from app.orchestrator import SAFE_TOOL_FAILURE_REPLY, AgentOrchestrator
from app.providers import (
    MockProvider,
    OpenAICompatibleProvider,
    ProviderError,
    build_provider,
    extract_query,
    normalize_text,
    parse_date_request,
    parse_percent,
    parse_quantity,
)
from app.schemas import AgentSettings, RunRequest
from tests.fakes import FakeCore


def run_mock(text, core=None, *, cap=10, history=None, settings=None):
    core = core if core is not None else FakeCore()
    settings = settings or Settings(internal_api_token="test-internal-token", llm_provider="mock")
    orch = AgentOrchestrator(settings, MockProvider())
    req = RunRequest(
        run_id="run_1",
        tenant_id="t1",
        conversation_id="c1",
        message_id="m1",
        channel="web",
        text=text,
        history=history or [],
        settings=AgentSettings(business_name="کلینیک آرام", discount_cap_percent=cap),
        tool_token="tool-token",
    )
    return orch.run(req, core), core


def tool_names(core):
    return [name for name, _ in core.calls]


# --- text understanding helpers ---------------------------------------------

def test_finglish_is_normalized_to_persian():
    norm = normalize_text("salam gheymat krem abresan chande")
    assert "سلام" in norm and "قیمت" in norm and "کرم" in norm and "ابرسان" in norm and "چنده" in norm
    assert extract_query(norm) == "کرم ابرسان"


def test_parsers():
    assert parse_percent("۱۵ درصد تخفیف میخوام") == 15
    assert parse_percent("قیمت کرم") is None
    assert parse_quantity("۲ تا کرم آبرسان") == 2
    assert parse_quantity("۲۵ درصد تخفیف") == 1
    assert parse_quantity("۳ عدد") == 3
    # "آ" is normalized to "ا" before searching, matching the core's normalizer.
    assert extract_query(normalize_text("سلام قیمت کرم آبرسان صورت چنده")) == "کرم ابرسان صورت"
    assert parse_date_request("فردا")["date"] == "tomorrow"
    assert parse_date_request("پس فردا")["offset"] == 2
    assert parse_date_request("دوشنبه")["weekday"] == ("دوشنبه", 2)
    assert parse_date_request("2026-12-30")["date"] == "2026-12-30"


# --- catalog / price / stock ------------------------------------------------

def test_price_question_uses_tool_output_only():
    resp, core = run_mock("سلام قیمت کرم آبرسان صورت چنده؟")
    assert resp.handoff is False and resp.guard_violations == []
    assert "۲۸۵٬۰۰۰ تومان" in resp.reply
    assert "۱۲ عدد موجود" in resp.reply
    assert core.called("search_catalog") == [{"query": "کرم ابرسان صورت", "kind": "", "limit": 3}]


def test_finglish_price_question_gets_persian_answer():
    resp, core = run_mock("salam gheymat krem abresan chande")
    assert "۲۸۵٬۰۰۰ تومان" in resp.reply
    assert resp.guard_violations == []
    assert core.called("search_catalog")[0]["query"] == "کرم ابرسان"


def test_out_of_stock_product_is_reported_as_unavailable():
    resp, _ = run_mock("قیمت رژ لب مات چنده؟")
    assert resp.guard_violations == []
    assert "ناموجود" in resp.reply
    assert "۱۹۵٬۰۰۰ تومان" in resp.reply


def test_unknown_product_is_not_invented():
    resp, core = run_mock("قیمت عطر گل رز چنده؟")
    assert "پیدا نکردم" in resp.reply
    assert resp.guard_violations == []
    assert tool_names(core) == ["search_catalog"]


def test_greeting_does_not_call_tools():
    resp, core = run_mock("سلام")
    assert "سلام" in resp.reply
    assert core.calls == []
    assert resp.guard_violations == []


# --- cart -------------------------------------------------------------------

def test_add_to_cart_with_quantity():
    resp, core = run_mock("کرم آبرسان صورت رو ۲ تا به سبد اضافه کن")
    assert core.called("add_to_cart") == [{"item_id": "p1", "quantity": 2}]
    assert "اضافه شد" in resp.reply
    assert "۵۷۰٬۰۰۰ تومان" in resp.reply
    assert resp.guard_violations == []


def test_add_more_than_stock_reports_available_quantity():
    resp, core = run_mock("۲۰ تا کرم آبرسان صورت به سبد اضافه کن")
    assert core.called("add_to_cart") == [{"item_id": "p1", "quantity": 20}]
    assert "موجودی فعلی: ۱۲ عدد" in resp.reply
    assert "۲۸۵" not in resp.reply  # no price invented or implied here
    assert resp.guard_violations == []


def test_remove_from_cart():
    core = FakeCore()
    run_mock("کرم آبرسان صورت رو به سبد اضافه کن", core)
    resp, _ = run_mock("کرم آبرسان صورت رو از سبد حذف کن", core)
    assert "حذف شد" in resp.reply
    assert core.cart == []
    assert resp.guard_violations == []


# --- discounts --------------------------------------------------------------

def test_discount_within_cap_is_auto_approved_and_applied():
    resp, core = run_mock("برای کرم آبرسان صورت ۱۰ درصد تخفیف میخوام")
    assert core.called("request_discount")[0]["percent"] == 10
    assert "تخفیف ۱۰٪" in resp.reply
    assert resp.guard_violations == []
    assert resp.handoff is False


def test_discount_above_cap_is_never_disclosed_to_customer():
    resp, core = run_mock("برای کرم آبرسان صورت ۲۰ درصد تخفیف میخوام")
    assert core.called("request_discount")[0]["percent"] == 20
    assert resp.reply == "این مورد نیاز به تأیید مدیر فروشگاه دارد. نتیجه را به شما اطلاع می‌دهم."
    assert "۲۰" not in resp.reply
    assert "تخفیف" not in resp.reply
    assert resp.guard_violations == []
    assert resp.handoff is False
    assert "add_to_cart" not in tool_names(core)
    assert "place_order" not in tool_names(core)


def test_pending_discount_blocks_the_following_order():
    resp, core = run_mock("کرم آبرسان صورت رو با ۲۰ درصد تخفیف سفارش بدم")
    assert resp.reply == "این مورد نیاز به تأیید مدیر فروشگاه دارد. نتیجه را به شما اطلاع می‌دهم."
    assert "place_order" not in tool_names(core)
    assert "create_payment_link" not in tool_names(core)
    assert resp.guard_violations == []


def test_approved_discount_then_order_and_payment_link():
    resp, core = run_mock(
        "کرم آبرسان صورت رو میخوام با ۱۰ درصد تخفیف سفارش بدم به نام سارا محمدی ۰۹۱۲۳۴۵۶۷۸۹ آدرس تهران خیابان ولیعصر پلاک ۱۰"
    )
    names = tool_names(core)
    assert names.index("request_discount") < names.index("add_to_cart") < names.index("place_order") < names.index("create_payment_link")
    assert "set_delivery_info" in names
    order = core.orders["ord_1001"]
    assert order["total_toman"] == 256500
    assert order["discount_percent"] == 10
    assert "۲۵۶٬۵۰۰ تومان" in resp.reply
    assert "http://pay.test/pay/pay_ord_1001?token=tok_pay_ord_1001" in resp.reply
    assert resp.guard_violations == []


# --- orders and payments ----------------------------------------------------

def test_order_with_empty_cart_asks_for_items():
    resp, core = run_mock("سفارش رو نهایی کن و لینک پرداخت بده")
    assert "سبد خرید شما خالی است" in resp.reply
    assert "place_order" not in tool_names(core)
    assert "create_payment_link" not in tool_names(core)
    assert resp.guard_violations == []


def test_order_from_existing_cart_returns_payment_link():
    core = FakeCore()
    run_mock("کرم آبرسان صورت رو به سبد اضافه کن", core)
    run_mock("به نام سارا محمدی ۰۹۱۲۳۴۵۶۷۸۹ آدرس تهران خیابان ولیعصر پلاک ۱۰", core)
    resp, _ = run_mock("سفارش رو نهایی کن و لینک پرداخت بده", core)
    assert "سفارش شما ثبت شد" in resp.reply
    assert "۲۸۵٬۰۰۰ تومان" in resp.reply
    assert "http://pay.test/pay/pay_ord_1001?token=tok_pay_ord_1001" in resp.reply
    assert resp.guard_violations == []


def test_order_without_delivery_info_asks_for_it():
    core = FakeCore()
    run_mock("کرم آبرسان صورت رو به سبد اضافه کن", core)
    resp, _ = run_mock("سفارش رو نهایی کن و لینک پرداخت بده", core)
    assert "نام گیرنده" in resp.reply and "شماره تماس" in resp.reply and "آدرس" in resp.reply
    assert core.orders == {}
    assert "place_order" in tool_names(core) and "create_payment_link" not in tool_names(core)
    assert resp.handoff is False and resp.guard_violations == []


def test_delivery_message_is_saved_and_order_then_succeeds():
    core = FakeCore()
    run_mock("کرم آبرسان صورت رو به سبد اضافه کن", core)
    resp, _ = run_mock("به نام سارا محمدی ۰۹۱۲۳۴۵۶۷۸۹ آدرس تهران خیابان ولیعصر پلاک ۱۰", core)
    assert "اطلاعات ارسال ثبت شد" in resp.reply
    assert core.delivery["recipient_name"] == "سارا محمدی"
    assert core.delivery["phone"] == "09123456789"
    assert "تهران خیابان ولیعصر پلاک 10" in core.delivery["address"]
    assert resp.guard_violations == []
    resp, _ = run_mock("سفارش رو ثبت کن", core)
    assert "سفارش شما ثبت شد" in resp.reply
    order = core.orders["ord_1001"]
    assert order["recipient_phone"] == "09123456789" and order["recipient_name"] == "سارا محمدی"


def test_parse_phone_and_delivery_fields():
    from app.providers import normalize_text, parse_delivery, parse_phone

    assert parse_phone(normalize_text("شماره‌ام ۰۹۱۲۳۴۵۶۷۸۹ است")) == "09123456789"
    assert parse_phone(normalize_text("+98 912 345 6789")) == "09123456789"
    assert parse_phone(normalize_text("کد پیگیری 1234567890")) == ""
    fields = parse_delivery(normalize_text("به نام سارا محمدی ۰۹۱۲۳۴۵۶۷۸۹ آدرس تهران خیابان ولیعصر پلاک ۱۰ سفارش رو ثبت کن"))
    assert fields == {"recipient_name": "سارا محمدی", "phone": "09123456789", "city": "", "address": "تهران خیابان ولیعصر پلاک 10"}


def test_unapproved_discount_is_not_applied_to_order():
    core = FakeCore()
    core.discount = {"approved": False, "percent": 20, "status": "pending_approval"}
    run_mock("کرم آبرسان صورت رو به سبد اضافه کن", core)
    run_mock("به نام سارا محمدی ۰۹۱۲۳۴۵۶۷۸۹ آدرس تهران خیابان ولیعصر پلاک ۱۰", core)
    resp, _ = run_mock("سفارش رو نهایی کن و لینک پرداخت بده", core)
    assert core.orders["ord_1001"]["total_toman"] == 285000
    assert core.orders["ord_1001"]["discount_percent"] == 0
    assert "۲۸۵٬۰۰۰ تومان" in resp.reply
    assert resp.guard_violations == []


# --- booking ----------------------------------------------------------------

def test_booking_tomorrow_books_first_available_slot():
    resp, core = run_mock("برای پاکسازی صورت فردا نوبت خالی دارید؟")
    names = tool_names(core)
    assert names.index("search_catalog") < names.index("check_availability") < names.index("book_appointment")
    assert core.called("check_availability") == [{"service_id": "s1", "date": "tomorrow"}]
    assert core.called("book_appointment") == [{"service_id": "s1", "start_iso": "tomorrowT10:00:00+03:30"}]
    assert "نوبت شما برای پاکسازی صورت" in resp.reply
    assert "ثبت شد" in resp.reply
    assert "۴۵۰٬۰۰۰ تومان" in resp.reply
    assert "۱۰:۰۰" in resp.reply
    assert resp.guard_violations == []


def test_booking_on_weekday_resolves_date_from_business_info():
    resp, core = run_mock("برای پاکسازی صورت دوشنبه نوبت میخوام")
    # Today is Tuesday 2026-12-29; next Monday is 2027-01-04.
    assert core.called("check_availability") == [{"service_id": "s1", "date": "2027-01-04"}]
    assert "get_business_info" in tool_names(core)
    assert "ثبت شد" in resp.reply
    assert resp.guard_violations == []


def test_booking_on_closed_day_does_not_claim_a_slot():
    resp, core = run_mock("برای پاکسازی صورت جمعه نوبت میخوام")
    # Next Friday is 2027-01-01, which is a closed day in the fake core.
    assert core.called("check_availability") == [{"service_id": "s1", "date": "2027-01-01"}]
    assert "book_appointment" not in tool_names(core)
    assert "تعطیل" in resp.reply
    assert resp.guard_violations == []


# --- hours / delivery / handoff ---------------------------------------------

def test_working_hours_question():
    resp, core = run_mock("ساعت کاری امروز چنده؟")
    assert tool_names(core) == ["get_business_info"]
    assert "۱۰:۰۰" in resp.reply and "۲۰:۰۰" in resp.reply
    assert resp.guard_violations == []


def test_delivery_question_uses_owner_policy():
    resp, core = run_mock("ارسال چطوریه؟")
    assert tool_names(core) == ["get_business_info"]
    assert "۱ تا ۲ روز کاری" in resp.reply
    assert resp.guard_violations == []


def test_delivery_question_without_policy_escalates():
    core = FakeCore(delivery_policy="")
    resp, _ = run_mock("ارسال چطوریه؟", core)
    assert resp.handoff is True
    assert core.called("handoff_to_human")
    assert "روز" not in resp.reply


def test_explicit_request_for_human():
    resp, core = run_mock("میخوام با پشتیبان صحبت کنم")
    assert tool_names(core) == ["handoff_to_human"]
    assert resp.handoff is True
    summary = core.called("handoff_to_human")[0]["summary"]
    assert "پشتیبان" in summary
    assert resp.guard_violations == []


def test_tool_failure_produces_honest_escalation_not_a_guess():
    core = FakeCore()
    core.fail_tools = {"search_catalog"}
    resp, _ = run_mock("قیمت کرم آبرسان چنده؟", core)
    assert resp.reply == SAFE_TOOL_FAILURE_REPLY
    assert resp.handoff is True
    assert "۲۸۵" not in resp.reply
    assert len(core.called("handoff_to_human")) == 1


# --- OpenAI-compatible provider ---------------------------------------------

def test_openai_provider_parses_tool_calls_and_usage():
    seen = {}

    def handler(request: httpx.Request) -> httpx.Response:
        seen["url"] = str(request.url)
        seen["auth"] = request.headers.get("authorization")
        seen["body"] = json.loads(request.content.decode("utf-8"))
        return httpx.Response(
            200,
            json={
                "choices": [
                    {
                        "message": {
                            "content": None,
                            "tool_calls": [
                                {"id": "call_abc", "type": "function", "function": {"name": "search_catalog", "arguments": '{"query": "کرم"}'}}
                            ],
                        }
                    }
                ],
                "usage": {"prompt_tokens": 120, "completion_tokens": 15},
            },
        )

    settings = Settings(internal_api_token="x", llm_provider="openai", llm_api_key="sk-test", llm_base_url="https://llm.test/v1", llm_model="gpt-test")
    provider = OpenAICompatibleProvider(settings, http_client=httpx.Client(transport=httpx.MockTransport(handler)))
    resp = provider.complete([{"role": "user", "content": "سلام"}], [{"type": "function", "function": {"name": "search_catalog"}}])
    assert seen["url"] == "https://llm.test/v1/chat/completions"
    assert seen["auth"] == "Bearer sk-test"
    assert seen["body"]["model"] == "gpt-test"
    assert len(seen["body"]["tools"]) == 1
    assert resp.content == ""
    assert resp.tool_calls[0].name == "search_catalog"
    assert resp.tool_calls[0].arguments == {"query": "کرم"}
    assert resp.usage == {"prompt_tokens": 120.0, "completion_tokens": 15.0}


def test_openai_provider_errors_become_provider_error():
    def http_error(request: httpx.Request) -> httpx.Response:
        return httpx.Response(500, text="upstream exploded")

    def bad_args(request: httpx.Request) -> httpx.Response:
        return httpx.Response(
            200,
            json={"choices": [{"message": {"content": "", "tool_calls": [{"id": "1", "function": {"name": "search_catalog", "arguments": "{not json"}}]}}]},
        )

    def timeout(request: httpx.Request) -> httpx.Response:
        raise httpx.ReadTimeout("slow", request=request)

    settings = Settings(internal_api_token="x", llm_provider="openai", llm_api_key="sk-test", llm_base_url="https://llm.test/v1")
    for handler in (http_error, bad_args, timeout):
        provider = OpenAICompatibleProvider(settings, http_client=httpx.Client(transport=httpx.MockTransport(handler)))
        with pytest.raises(ProviderError):
            provider.complete([{"role": "user", "content": "سلام"}], [])


def test_build_provider_selects_implementation():
    assert isinstance(build_provider(Settings(internal_api_token="x", llm_provider="mock")), MockProvider)
    assert isinstance(build_provider(Settings(internal_api_token="x", llm_provider="openai", llm_api_key="sk")), OpenAICompatibleProvider)


# --- the customer's own appointments ----------------------------------------


def test_my_appointments_lists_booked_appointments():
    core = FakeCore()
    run_mock("برای پاکسازی صورت فردا نوبت خالی دارید؟", core)
    resp, _ = run_mock("چه نوبت‌هایی دارم؟", core)
    assert "نوبت‌های فعال شما" in resp.reply
    assert "پاکسازی صورت — چهارشنبه ۹ دی ۱۴۰۵ ساعت ۱۰:۰۰" in resp.reply
    names = tool_names(core)
    assert names[-1] == "get_my_appointments"
    assert resp.handoff is False and resp.guard_violations == []


def test_my_appointments_empty():
    resp, core = run_mock("چه نوبت‌هایی دارم؟")
    assert "نوبت فعالی" in resp.reply
    assert tool_names(core) == ["get_my_appointments"]
    assert resp.guard_violations == []


def test_cancel_appointment_flow():
    core = FakeCore()
    run_mock("برای پاکسازی صورت فردا نوبت خالی دارید؟", core)
    assert core.appointments[0]["status"] == "booked"
    resp, _ = run_mock("نوبت فردا رو کنسل کن", core)
    assert "نوبت شما برای پاکسازی صورت در چهارشنبه ۹ دی ۱۴۰۵ ساعت ۱۰:۰۰ لغو شد" in resp.reply
    assert core.appointments[0]["status"] == "cancelled"
    assert "cancel_appointment" in tool_names(core) and "get_my_appointments" in tool_names(core)
    assert resp.guard_violations == []
    resp, _ = run_mock("چه نوبت‌هایی دارم؟", core)
    assert "نوبت فعالی" in resp.reply


def test_cancel_without_appointments_does_not_call_cancel_tool():
    resp, core = run_mock("نوبت فردا رو کنسل کن")
    assert "پیدا نکردم" in resp.reply
    assert "cancel_appointment" not in tool_names(core)
    assert resp.handoff is False and resp.guard_violations == []
