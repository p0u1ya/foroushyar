"""Pick only the tools relevant to the current step of a conversation.

Used only in compact mode (``LLM_COMPACT_REQUESTS=true``, an opt-in escape
hatch for rate-limited providers where large requests are throttled).
Production sends all tools with full descriptions on every call.

In compact mode requests stay small:

* intent is detected from the customer's current message (Persian or Finglish,
  using the same normalisation as the rules provider);
* the first step offers the tools of that intent; later steps are narrowed to
  what the flow still needs, based on the tools that already succeeded in this
  run (``search_catalog`` → ``add_to_cart`` → ``place_order`` →
  ``create_payment_link`` → nothing but handoff);
* ``handoff_to_human`` is always offered, so the model can escalate at any step.

The returned list is ordered primary-flow first; at most ``MAX_TOOLS`` compact
schemas are returned.
"""
from __future__ import annotations

from typing import Any, Iterable

from .providers import extract_query, normalize_text, parse_percent, parse_phone
from .tool_specs import TOOL_SPECS_COMPACT

TOOLS_BY_NAME: dict[str, dict[str, Any]] = {t["function"]["name"]: t for t in TOOL_SPECS_COMPACT}
HANDOFF = "handoff_to_human"
MAX_TOOLS = 9  # including handoff_to_human

# Tools per intent group, in the order the model normally needs them.
_GROUP_TOOLS: dict[str, tuple[str, ...]] = {
    "browse": ("search_catalog",),
    "cart": ("search_catalog", "add_to_cart", "remove_from_cart", "get_cart"),
    "order": ("get_cart", "place_order", "set_delivery_info", "create_payment_link"),
    "booking": ("get_business_info", "search_catalog", "check_availability", "book_appointment"),
    "my_appointments": ("get_my_appointments", "cancel_appointment"),
    "delivery": ("set_delivery_info",),
    "discount": ("request_discount",),
    "info": ("get_business_info",),
}
_GROUP_ORDER = ("browse", "cart", "order", "booking", "my_appointments", "delivery", "discount", "info")
# Useful but optional: appended only when the budget allows.
_SECONDARY = ("get_catalog_item",)

# Keywords are matched against ``normalize_text`` output (Finglish already
# translated to Persian, «آ»→«ا», ZWNJ→space, punctuation removed).
_HUMAN = ("پشتیبان", "اپراتور", "انسان", "کارشناس", "مدیر", "شکایت", "human", "operator")
_GREETING = ("سلام", "درود", "وقت بخیر", "روز بخیر", "شب بخیر", "hi", "hello")
_PRICE = ("قیمت", "قیمتش", "چنده", "چقدر", "هزینه", "گرون", "ارزون")
_STOCK = ("موجود", "موجودی", "هست", "هستش", "دارید", "دارین", "داری", "ناموجود", "تمام شده")
_ADD = ("اضافه", "سبد", "بخرم", "بخر", "خرید")
_REMOVE = ("حذف", "پاک کن", "بردار", "کم کن")
_ORDER = ("سفارش", "ثبت", "ثبتش", "نهایی", "فاکتور")
_PAYMENT = ("پرداخت", "لینک")
_BOOKING = ("نوبت", "رزرو", "appointment")
_SLOT = ("خالی", "ازاد")
_WHEN = ("ساعت", "زمان", "فردا", "امروز", "پس فردا")
_MY_APPOINTMENTS = (
    "نوبت های من", "نوبت هایم", "نوبت هام", "نوبت های فعال", "چه نوبت", "نوبت دارم",
    "رزروهای من", "رزروهام", "رزرو های من", "my appointments",
)
_CANCEL = ("کنسل", "لغو")
_DISCOUNT = ("تخفیف", "درصد")
_HOURS = ("ساعت کاری", "ساعات کاری", "ساعت کار", "باز هستید", "بازید", "تعطیل", "چه ساعتی")
_POLICY = ("شرایط ارسال", "هزینه ارسال", "سیاست ارسال", "پست", "تحویل", "چند روز")
_DELIVERY_WORDS = ("ارسال", "پست", "تحویل")
# Phone or any of these markers means the customer is giving delivery details
# (a bare address like «تهران، خیابان طالقانی، کوچه دوم، پلاک ۸» has no phone).
_DELIVERY_FIELDS = (
    "ادرس", "گیرنده", "کد پستی", "خیابان", "کوچه", "پلاک", "واحد", "طبقه", "بلوار", "میدان",
    "شهرستان", "استان", "به نام",
)
# Short confirmations ("بله") after the assistant offered to place the order.
_CONFIRM = ("بله", "اره", "آره", "باشه", "حتما", "بلی", "اوکی", "ok", "okay", "yes", "قبوله", "میخوام")
_ORDER_OFFER = ("ثبت", "سفارش", "سبد", "لینک پرداخت", "نهایی", "بفرستم", "براتون")


def _has(norm: str, words: Iterable[str]) -> bool:
    for w in words:
        if w in norm:
            return True
    return False


def _detect_groups(norm: str, last_assistant: str = "") -> set[str]:
    """Map the customer's current message to the intent groups it needs."""
    if _has(norm, _HUMAN):
        return set()  # handoff only

    groups: set[str] = set()
    query = extract_query(norm)
    percent = parse_percent(norm)
    phone = bool(parse_phone(norm))

    wants_remove = _has(norm, _REMOVE)
    wants_add = _has(norm, _ADD) and not wants_remove
    wants_payment = _has(norm, _PAYMENT)
    wants_order = _has(norm, _ORDER) or wants_payment
    wants_my_appointments = _has(norm, _MY_APPOINTMENTS)
    wants_cancel_appointment = _has(norm, _CANCEL) and _has(norm, _BOOKING)
    wants_booking = (
        (_has(norm, _BOOKING) or (_has(norm, _SLOT) and _has(norm, _WHEN)))
        and not wants_my_appointments
        and not wants_cancel_appointment
    )
    wants_discount = _has(norm, _DISCOUNT) or percent is not None
    wants_hours = _has(norm, _HOURS)
    wants_policy = _has(norm, _POLICY) or (_has(norm, _DELIVERY_WORDS) and not wants_order)
    wants_delivery_fields = phone or _has(norm, _DELIVERY_FIELDS)

    # "Cancel my order" is not an agent tool: escalate straight away.
    if _has(norm, _CANCEL) and _has(norm, _ORDER) and not _has(norm, _BOOKING):
        return set()

    # "بله" in reply to "shall I place the order for you?" continues the order
    # flow even though the message itself has no order keyword.
    if (
        not wants_booking
        and not wants_my_appointments
        and len(norm.split()) <= 3
        and _has(norm, _CONFIRM)
        and _has(normalize_text(last_assistant), _ORDER_OFFER)
    ):
        wants_add = True
        wants_order = True
        wants_delivery_fields = False

    if wants_cancel_appointment or wants_my_appointments:
        groups.add("my_appointments")
    if wants_booking:
        groups.add("booking")
    if wants_remove or wants_add:
        groups.add("cart")
    if wants_order:
        groups.add("order")
    if wants_discount:
        groups.add("discount")
    if wants_hours or wants_policy:
        groups.add("info")
    if wants_delivery_fields:
        groups.add("delivery")

    wants_catalog = bool(query) or _has(norm, _PRICE) or _has(norm, _STOCK)
    if wants_catalog and not wants_delivery_fields:
        if "order" in groups and "cart" not in groups and query:
            # "Order X for me": the model may need to add X to the cart first.
            groups.add("cart")
        if not (groups & {"browse", "cart", "booking", "my_appointments", "info"}):
            groups.add("browse")
    return groups


def _intent_names(groups: set[str]) -> list[str]:
    names: list[str] = []
    for group in _GROUP_ORDER:
        if group not in groups:
            continue
        for name in _GROUP_TOOLS[group]:
            if name not in names:
                names.append(name)
    if "browse" in groups:
        for name in _SECONDARY:
            if name not in names:
                names.append(name)
    return names


# Priority-ordered follow-up sets for compact mode. The most needed tools come
# first; the orchestrator's byte budget drops schemas from the end (the least
# needed) when a request would otherwise exceed 8 KB, and handoff is always
# kept. Order flows keep search_catalog available at every step so the model
# can look up the right item id instead of guessing one from memory.
_CHAIN_ADD = ["add_to_cart", "get_cart", "place_order", "set_delivery_info", "create_payment_link", "search_catalog", "remove_from_cart"]
_CHAIN_CART = ["search_catalog", "add_to_cart", "place_order", "set_delivery_info", "create_payment_link", "get_cart", "remove_from_cart"]
_CHAIN_DELIVERY = ["get_cart", "place_order", "create_payment_link", "set_delivery_info", "search_catalog", "add_to_cart"]


def _step_names(groups: set[str], called: list[str]) -> list[str]:
    """Tools still needed after the tools that already succeeded, in call order."""
    last = called[-1]
    wants_order = "order" in groups
    wants_cart = "cart" in groups
    wants_booking = "booking" in groups
    wants_appointments = "my_appointments" in groups
    wants_discount = "discount" in groups
    # A delivery message ("0999…") or a confirmation ("بله") carries no order
    # keyword, but the tools already called in this run show we are in an
    # order flow — keep the whole order chain available.
    in_order_flow = (
        wants_cart
        or wants_order
        or "delivery" in groups
        or any(t in called for t in ("set_delivery_info", "get_cart", "add_to_cart", "remove_from_cart", "place_order"))
    )

    if last in ("create_payment_link", "book_appointment", "cancel_appointment"):
        return []  # flow finished: the model only needs to reply
    if last == "place_order":
        # place_order may have answered missing_delivery_info or empty_cart;
        # keep the tools needed to recover or to continue to payment.
        return ["create_payment_link", "set_delivery_info", "get_cart", "search_catalog", "add_to_cart"]
    if last == "get_cart":
        return list(_CHAIN_CART)
    if last == "set_delivery_info":
        # Delivery details are collected for an order, so the order chain stays
        # available even when this message did not repeat "order".
        return list(_CHAIN_DELIVERY)
    if last == "check_availability":
        return ["check_availability", "book_appointment"]
    if last == "get_my_appointments":
        return ["get_my_appointments", "cancel_appointment"] if wants_appointments else []
    if last in ("search_catalog", "get_catalog_item"):
        if wants_booking:
            return ["search_catalog", "get_business_info", "check_availability", "book_appointment"]
        if wants_discount and not in_order_flow:
            return ["request_discount", "search_catalog", "get_catalog_item", "add_to_cart", "get_cart", "place_order"]
        if in_order_flow:
            return list(_CHAIN_ADD)
        return ["search_catalog", "get_catalog_item"]
    if last in ("add_to_cart", "remove_from_cart"):
        return list(_CHAIN_ADD)
    if last == "request_discount":
        if wants_cart or wants_order:
            return ["search_catalog", "add_to_cart", "get_cart", "place_order", "set_delivery_info", "create_payment_link"]
        return []
    if last == "get_business_info":
        if wants_booking:
            return ["search_catalog", "check_availability", "book_appointment"]
        return []
    return _intent_names(groups)


def _handoff_only(norm: str) -> bool:
    if _has(norm, _HUMAN):
        return True
    # "Cancel my order" is not an agent tool: escalate straight away.
    return _has(norm, _CANCEL) and _has(norm, _ORDER) and not _has(norm, _BOOKING)


def select_tools(
    text: str,
    called: Iterable[str] | None = None,
    *,
    limit: int = MAX_TOOLS,
    last_assistant: str = "",
) -> list[dict[str, Any]]:
    """Return the compact tool schemas to send for the current step.

    ``text`` is the customer's current message; ``called`` holds the names of
    tools that already succeeded in this run, in call order; ``last_assistant``
    is the previous bot reply (used to recognise confirmations like «بله»).
    """
    history = list(called or [])
    norm = normalize_text(text or "")
    if _handoff_only(norm):
        return [TOOLS_BY_NAME[HANDOFF]]
    groups = _detect_groups(norm, last_assistant)
    names = _step_names(groups, history) if history else _intent_names(groups)

    budget = max(1, limit - 1)  # one slot is always kept for handoff
    chosen = names[:budget]
    chosen.append(HANDOFF)
    return [TOOLS_BY_NAME[name] for name in dict.fromkeys(chosen)]


def tool_names(
    text: str, called: Iterable[str] | None = None, *, limit: int = MAX_TOOLS, last_assistant: str = ""
) -> list[str]:
    """Names only (used by tests and logs)."""
    return [t["function"]["name"] for t in select_tools(text, called, limit=limit, last_assistant=last_assistant)]
