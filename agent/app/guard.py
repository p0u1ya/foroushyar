"""Deterministic reply guard for the agent's golden rule.

The LLM is not trusted. After it produces a final Persian reply, every
currency amount, discount percentage, clock time, URL, stock claim, booking
claim, order/payment claim and delivery-day promise is checked against the
outputs of tools that actually succeeded in this run. Anything unbacked is a
violation; the orchestrator then repairs once or replaces the reply with an
honest handoff message.
"""
from __future__ import annotations

import re
from dataclasses import dataclass, field
from datetime import datetime
from typing import Any, Iterable
from zoneinfo import ZoneInfo

from .schemas import GuardViolation

TEHRAN = ZoneInfo("Asia/Tehran")
_DIGIT_TRANS = str.maketrans("۰۱۲۳۴۵۶۷۸۹٠١٢٣٤٥٦٧٨٩", "01234567890123456789")

PRICE_KEYS = {
    "price_toman", "unit_price_toman", "line_total_toman", "subtotal_toman",
    "discount_toman", "total_toman", "amount_toman",
}
STOCK_KEYS = {"stock", "in_stock", "available_stock"}
TIME_TEXT_KEYS = {"time_label", "jalali_label", "jalali_now", "open", "close"}
TIME_ISO_KEYS = {"start_iso", "end_iso", "now_iso"}


def normalize_digits(text: str) -> str:
    return str(text).translate(_DIGIT_TRANS)


def _plain(text: str) -> str:
    text = normalize_digits(text)
    text = re.sub(r"[\u200c\u200e\u200f]", " ", text)
    return re.sub(r"\s+", " ", text)


def extract_prices(text: str) -> list[tuple[int, str]]:
    """Return (toman_amount, raw_match) for every currency mention."""
    norm = normalize_digits(text)
    out: list[tuple[int, str]] = []
    pattern = re.compile(r"(?<![\d.])(\d[\d,٬،]*(?:\.\d+)?)\s*(هزار|میلیون|میلیارد)?\s*(تومان|تومن|ریال)")
    for m in pattern.finditer(norm):
        raw_num = re.sub(r"[,٬،]", "", m.group(1))
        try:
            value = float(raw_num)
        except ValueError:
            continue
        mult = {"هزار": 1_000, "میلیون": 1_000_000, "میلیارد": 1_000_000_000}.get(m.group(2) or "", 1)
        value *= mult
        if m.group(3) == "ریال":
            value /= 10
        out.append((int(round(value)), m.group(0)))
    return out


def extract_percents(text: str) -> list[int]:
    norm = normalize_digits(text)
    out: list[int] = []
    for m in re.finditer(r"(\d+(?:\.\d+)?)\s*(?:٪|%|درصد)", norm):
        try:
            out.append(int(round(float(m.group(1)))))
        except ValueError:
            continue
    return out


def extract_times(text: str) -> list[str]:
    norm = normalize_digits(text)
    found: set[str] = set()
    for m in re.finditer(r"(?<!\d)(\d{1,2}):(\d{2})(?!\d)", norm):
        h, mi = int(m.group(1)), int(m.group(2))
        if 0 <= h <= 23 and 0 <= mi <= 59:
            found.add(f"{h:02d}:{mi:02d}")
    for m in re.finditer(r"ساعت\s+(\d{1,2})(?!\s*[:0-9])", norm):
        h = int(m.group(1))
        if 0 <= h <= 23:
            found.add(f"{h:02d}:00")
    return sorted(found)


def extract_urls(text: str) -> list[str]:
    urls = []
    for m in re.finditer(r"https?://[^\s<>\"']+", text):
        urls.append(m.group(0).rstrip(".,;:!?)]}»…"))
    return urls


def _walk(obj: Any, key: str = "") -> Iterable[tuple[str, Any]]:
    if isinstance(obj, dict):
        for k, v in obj.items():
            yield from _walk(v, k)
    elif isinstance(obj, list):
        for item in obj:
            yield from _walk(item, key)
    else:
        yield key, obj


def _as_int(value: Any) -> int | None:
    if isinstance(value, bool):
        return None
    if isinstance(value, int):
        return value
    if isinstance(value, float) and value.is_integer():
        return int(value)
    if isinstance(value, str) and value.strip().lstrip("-").isdigit():
        return int(value.strip())
    return None


def _time_from_text(value: str) -> set[str]:
    out: set[str] = set()
    for m in re.finditer(r"(?<!\d)(\d{1,2}):(\d{2})(?!\d)", normalize_digits(value)):
        h, mi = int(m.group(1)), int(m.group(2))
        if 0 <= h <= 23 and 0 <= mi <= 59:
            out.add(f"{h:02d}:{mi:02d}")
    return out


def _time_from_iso(value: str) -> set[str]:
    try:
        dt = datetime.fromisoformat(value.replace("Z", "+00:00"))
    except ValueError:
        return set()
    if dt.tzinfo is None:
        return set()
    local = dt.astimezone(TEHRAN)
    return {local.strftime("%H:%M")}


@dataclass
class ToolEvidence:
    prices: set[int] = field(default_factory=set)
    approved_percents: set[int] = field(default_factory=set)
    has_approved_discount: bool = False
    has_pending_discount: bool = False
    has_discount_attempt: bool = False
    stock_positive: bool = False
    stock_negative: bool = False
    has_stock_info: bool = False
    payment_urls: set[str] = field(default_factory=set)
    times: set[str] = field(default_factory=set)
    has_availability: bool = False
    has_available_slots: bool = False
    has_booking: bool = False
    has_order: bool = False
    has_paid: bool = False
    delivery_numbers: set[int] | None = None


def collect_evidence(tool_records: Iterable[dict[str, Any]]) -> ToolEvidence:
    ev = ToolEvidence()
    for rec in tool_records:
        if not rec.get("ok"):
            continue
        name = str(rec.get("name", ""))
        data = rec.get("data")
        if not isinstance(data, dict):
            continue
        if name == "request_discount":
            ev.has_discount_attempt = True
            if data.get("approved") is True:
                ev.has_approved_discount = True
                p = _as_int(data.get("percent"))
                if p is not None:
                    ev.approved_percents.add(p)
            elif data.get("status") == "pending_approval" or data.get("approved") is False:
                ev.has_pending_discount = True
        if name == "check_availability":
            ev.has_availability = True
            slots = data.get("slots")
            if isinstance(slots, list) and len(slots) > 0:
                ev.has_available_slots = True
        if name == "book_appointment" and data.get("booked") is True:
            ev.has_booking = True
            ev.has_order = True
        if name == "place_order" and data.get("placed") is True:
            order = data.get("order") if isinstance(data.get("order"), dict) else {}
            if order.get("order_id"):
                ev.has_order = True
            if order.get("paid") is True or order.get("status") == "paid":
                ev.has_paid = True
        if name == "create_payment_link":
            if data.get("order_id") and not data.get("reason"):
                ev.has_order = True
            if data.get("already_paid") is True:
                ev.has_paid = True
        if name in ("add_to_cart", "place_order") and data.get("reason") == "insufficient_stock":
            ev.stock_negative = True
            ev.has_stock_info = True
            avail = _as_int(data.get("available_stock"))
            if avail is not None and avail > 0:
                ev.stock_positive = True

        for key, val in _walk(data):
            if (key in PRICE_KEYS or key.endswith("_toman")) and not isinstance(val, bool):
                n = _as_int(val)
                if n is not None:
                    ev.prices.add(n)
            if key == "discount_percent":
                n = _as_int(val)
                if n is not None and n > 0:
                    ev.approved_percents.add(n)
                    ev.has_approved_discount = True
            if key == "stock":
                n = _as_int(val)
                if n is not None:
                    ev.has_stock_info = True
                    if n > 0:
                        ev.stock_positive = True
                    else:
                        ev.stock_negative = True
            if key == "in_stock" and isinstance(val, bool):
                ev.has_stock_info = True
                if val:
                    ev.stock_positive = True
                else:
                    ev.stock_negative = True
            if key == "payment_url" and isinstance(val, str) and val.strip():
                ev.payment_urls.add(val.strip())
            if key in TIME_TEXT_KEYS and isinstance(val, str):
                ev.times |= _time_from_text(val)
            if key in TIME_ISO_KEYS and isinstance(val, str):
                ev.times |= _time_from_iso(val)
            if key == "delivery_policy" and isinstance(val, str):
                if ev.delivery_numbers is None:
                    ev.delivery_numbers = set()
                ev.delivery_numbers |= {int(x) for x in re.findall(r"\d+", normalize_digits(val))}
    return ev


_BOOKING_CLAIM = re.compile(
    r"(نوبت|رزرو)[^.!؟?\n]{0,100}(ثبت\s*(شد|شده|است)|تایید\s*(شد|شده|است)|تأیید\s*(شد|شده|است)|رزرو\s*(شد|شده|است)|گرفتم|قطعی\s*(شد|شده))"
)
# "این زمان قبلاً رزرو شده است" reports a failed booking, not a confirmed one;
# strip it before looking for positive booking claims.
_NEG_BOOKING = re.compile(r"(?:قبلاً|قبلا|از قبل|از طرف\s+\S+)\s+رزرو\s+شده(?:\s+است)?")
# An availability claim needs a time word ("وقت خالی داریم") or "خالی داریم/هست".
# Bare "خالی است" is excluded on purpose: "سبد خرید شما خالی است" is not a slot claim.
_AVAILABILITY_CLAIM = re.compile(
    r"(نوبت|وقت|زمان|ساعت)[^.!؟?\n]{0,25}(خالی|آزاد)|(خالی|آزاد)\s*(داریم|دارم|داره|دارید|هست|هستش)"
)
_ORDER_CLAIM = re.compile(r"سفارش[^.!؟?\n]{0,80}(ثبت(?:\s*و\s*پرداخت)?\s*(شد|شده|است)|نهایی\s*(شد|شده|است))")
_PAYMENT_CLAIM = re.compile(r"پرداخت[^.!؟?\n]{0,40}(تایید|تأیید|موفق|انجام)\s*(شد|شده|است)?|پرداخت\s*(شد|شده|است)")
_NEG_STOCK = ("ناموجود", "موجود نیست", "موجودی کافی نیست", "موجودی کافی برای", "موجودی کافی ندارد", "تمام شده", "تکمیل شده")
_POS_STOCK = ("موجود است", "موجود داریم", "موجودی دارد", "موجوده", "موجود می‌باشد", "موجود میباشد")
_PROMISE_WORDS = ("می‌دهم", "میدهم", "می دهم", "اعمال", "تأیید", "تایید", "موافقت", "برای شما", "در نظر", "حتما", "قطعا")


def check_reply(reply: str, tool_records: Iterable[dict[str, Any]]) -> list[GuardViolation]:
    ev = collect_evidence(tool_records)
    violations: list[GuardViolation] = []
    seen: set[tuple[str, str]] = set()

    def add(rule: str, detail: str) -> None:
        if (rule, detail) not in seen:
            seen.add((rule, detail))
            violations.append(GuardViolation(rule=rule, detail=detail))

    plain = _plain(reply)

    # 1) Currency amounts must appear in tool outputs.
    for amount, raw in extract_prices(reply):
        if amount not in ev.prices:
            add("unverified_price", f"مبلغ «{raw}» ({amount} تومان) در خروجی ابزارها وجود ندارد")

    # 2) Discounts: above-cap pending requests must never be disclosed; any
    #    percentage needs an approved tool result.
    percents = extract_percents(reply)
    has_discount_word = "تخفیف" in plain
    if ev.has_pending_discount and not ev.has_approved_discount:
        if has_discount_word or percents:
            add("discount_pending_not_approved", "ذکر تخفیف یا درصد پیش از تأیید مالک ممنوع است")
    elif not ev.has_approved_discount:
        if percents:
            add("discount_without_approval", "درصد تخفیف بدون نتیجه تأییدشده ابزار ذکر شده است")
        elif has_discount_word:
            is_question = "?" in plain or "؟" in plain
            is_promise = any(w in plain for w in _PROMISE_WORDS)
            if not (is_question and not is_promise):
                add("discount_without_approval", "ذکر تخفیف بدون نتیجه تأییدشده ابزار")
    else:
        for p in percents:
            if p not in ev.approved_percents:
                add("unapproved_discount_percent", f"درصد {p}٪ در خروجی تأییدشده ابزار نیست")

    # 3) Clock times must come from slots, bookings, working hours or "now".
    for t in extract_times(reply):
        if t not in ev.times:
            add("unverified_time", f"ساعت {t} در خروجی ابزارها وجود ندارد")

    # 4) URLs are only allowed if they are payment links returned by the core.
    for url in extract_urls(reply):
        if url not in ev.payment_urls:
            add("unverified_url", f"لینک «{url}» از ابزار پرداخت برنگشته است")

    # 5) Booking / availability / order / payment claims need matching evidence.
    if _BOOKING_CLAIM.search(_NEG_BOOKING.sub(" ", plain)) and not ev.has_booking:
        add("unverified_booking", "تأیید رزرو بدون نتیجه موفق book_appointment")
    if _AVAILABILITY_CLAIM.search(plain) and not (ev.has_availability or ev.has_booking):
        add("unverified_availability", "اعلام زمان خالی بدون نتیجه check_availability")
    if _ORDER_CLAIM.search(plain) and not ev.has_order:
        add("unverified_order", "اعلام ثبت سفارش بدون نتیجه موفق place_order")
    if _PAYMENT_CLAIM.search(plain) and not ev.has_paid:
        add("unverified_payment", "اعلام پرداخت موفق بدون نتیجه پرداخت تأییدشده")

    # 6) Stock claims need stock evidence. Negative phrases are removed first
    #    because "ناموجود است" contains the positive phrase "موجود است".
    if any(p in plain for p in _NEG_STOCK) and not ev.stock_negative:
        add("unverified_out_of_stock", "اعلام ناموجودی بدون شواهد موجودی در خروجی ابزار")
    positive_text = plain
    for neg in _NEG_STOCK:
        positive_text = positive_text.replace(neg, " ")
    if any(p in positive_text for p in _POS_STOCK) and not ev.stock_positive:
        add("unverified_in_stock", "اعلام موجود بودن بدون شواهد موجودی در خروجی ابزار")

    # 7) Delivery-day promises must be contained in the owner's delivery policy.
    for m in re.finditer(r"(\d+)\s*(?:تا\s*(\d+)\s*)?روز", normalize_digits(plain)):
        for g in (m.group(1), m.group(2)):
            if g is None:
                continue
            if ev.delivery_numbers is None or int(g) not in ev.delivery_numbers:
                add("unverified_delivery_time", f"وعده «{m.group(0)}» در سیاست ارسال ثبت‌شده نیست")
    return violations
