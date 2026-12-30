"""Compact-mode tool routing: only the tools relevant to the current step."""
from __future__ import annotations

from app.tool_router import MAX_TOOLS, select_tools, tool_names
from app.tool_specs import TOOL_NAMES


def test_price_question_gets_catalog_tools_only():
    names = tool_names("سلام، قیمت کرم آبرسان صورت چنده؟")
    assert names == ["search_catalog", "get_catalog_item", "handoff_to_human"]


def test_finglish_price_question_is_routed_too():
    names = tool_names("salam gheymat kerem abresan chande?")
    assert names[:2] == ["search_catalog", "get_catalog_item"]
    assert names[-1] == "handoff_to_human"


def test_greeting_and_human_request_offer_only_handoff():
    assert tool_names("سلام") == ["handoff_to_human"]
    assert tool_names("سلام خوبی؟") == ["handoff_to_human"]
    assert tool_names("میخوام با پشتیبان صحبت کنم") == ["handoff_to_human"]
    assert tool_names("از سفارشتون شکایت دارم") == ["handoff_to_human"]


def test_booking_intent_gets_booking_tools():
    names = tool_names("برای پاکسازی صورت فردا نوبت خالی دارید؟")
    assert names == ["get_business_info", "search_catalog", "check_availability", "book_appointment", "handoff_to_human"]


def test_my_appointments_and_cancel_use_only_appointment_tools():
    assert tool_names("چه نوبت‌هایی دارم؟") == ["get_my_appointments", "cancel_appointment", "handoff_to_human"]
    names = tool_names("نوبت پاکسازی صورتم رو کنسل کن")
    assert names == ["get_my_appointments", "cancel_appointment", "handoff_to_human"]


def test_discount_intent_gets_only_request_discount():
    assert tool_names("تخفیف ۲۰ درصد میخوام") == ["request_discount", "handoff_to_human"]
    # A discount on a named product still needs the catalog lookup.
    names = tool_names("برای کرم آبرسان ۲۰ درصد تخفیف بدید")
    assert "request_discount" in names and "search_catalog" in names
    assert "place_order" not in names


def test_order_intent_gets_cart_and_order_tools_but_no_booking():
    names = tool_names("میخوام سفارش رو ثبت کنم و لینک پرداخت بده")
    assert {"get_cart", "place_order", "set_delivery_info", "create_payment_link"} <= set(names)
    assert not ({"check_availability", "book_appointment", "request_discount", "get_my_appointments"} & set(names))
    assert names[-1] == "handoff_to_human"


def test_order_with_product_name_also_offers_add_to_cart():
    names = tool_names("سفارش کرم آبرسان رو ثبت کن")
    assert {"search_catalog", "add_to_cart", "place_order", "create_payment_link"} <= set(names)
    assert names[-1] == "handoff_to_human"
    assert len(names) <= MAX_TOOLS


def test_delivery_details_offer_only_set_delivery_info():
    names = tool_names("نام علی رضایی شماره ۰۹۱۲۱۲۳۴۵۶۷ آدرس تهران خیابان ولیعصر پلاک ۱۰")
    assert names == ["set_delivery_info", "handoff_to_human"]


def test_follow_up_after_delivery_offers_order_tools():
    names = tool_names("نام علی رضایی شماره ۰۹۱۲۱۲۳۴۵۶۷ آدرس تهران", called=["set_delivery_info"])
    assert names == ["get_cart", "place_order", "set_delivery_info", "create_payment_link", "handoff_to_human"]


def test_follow_up_after_search_keeps_browse_only():
    assert tool_names("قیمت کرم آبرسان چنده؟", called=["search_catalog"]) == [
        "search_catalog", "get_catalog_item", "handoff_to_human",
    ]


def test_follow_up_narrows_as_the_order_flow_progresses():
    text = "سرم ویتامین سی رو اضافه کن و سفارش رو ثبت کن به نام سارا محمدی ۰۹۱۲۳۴۵۶۷۸۹ آدرس تهران"
    assert "add_to_cart" in tool_names(text, called=["set_delivery_info", "search_catalog"])
    assert "place_order" in tool_names(text, called=["search_catalog", "add_to_cart"])
    assert tool_names(text, called=["add_to_cart", "get_cart"]) == [
        "place_order", "set_delivery_info", "create_payment_link", "get_cart", "handoff_to_human",
    ]
    assert tool_names(text, called=["get_cart", "place_order"]) == [
        "set_delivery_info", "create_payment_link", "handoff_to_human",
    ]
    assert tool_names(text, called=["place_order", "create_payment_link"]) == ["handoff_to_human"]


def test_finished_flows_offer_only_handoff():
    assert tool_names("برای پاکسازی صورت فردا نوبت خالی دارید؟", called=["check_availability", "book_appointment"]) == ["handoff_to_human"]
    assert tool_names("تخفیف ۲۰ درصد میخوام", called=["request_discount"]) == ["handoff_to_human"]
    assert tool_names("ساعت کاریتون چنده؟", called=["get_business_info"]) == ["handoff_to_human"]
    assert tool_names("چه نوبت‌هایی دارم؟", called=["get_my_appointments", "cancel_appointment"]) == ["handoff_to_human"]


def test_cancel_order_and_unknown_requests_offer_only_handoff():
    assert tool_names("سفارش من رو لغو کن") == ["handoff_to_human"]


def test_hours_and_delivery_policy_offer_business_info():
    assert tool_names("ساعت کاریتون چنده؟") == ["get_business_info", "handoff_to_human"]
    assert tool_names("شرایط ارسال چیه؟") == ["get_business_info", "handoff_to_human"]


def test_never_more_than_the_cap_and_handoff_is_always_last():
    names = tool_names("میخوام ۲ تا کرم آبرسان اضافه کنم و سفارش ثبت کنم و لینک پرداخت بده و ساعت کاری و تخفیف")
    assert len(names) <= MAX_TOOLS
    assert names[-1] == "handoff_to_human"
    assert len(set(names)) == len(names)


def test_every_compact_tool_has_a_one_line_description():
    for text in ("قیمت کرم آبرسان", "نوبت فردا", "سفارش و پرداخت", "تخفیف ۱۰ درصد"):
        for tool in select_tools(text):
            desc = tool["function"]["description"]
            assert "\n" not in desc
            assert len(desc) <= 80, desc
            assert tool["function"]["name"] in TOOL_NAMES
