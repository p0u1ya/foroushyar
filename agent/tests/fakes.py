"""In-memory doubles for the Go core's tool API and the LLM provider."""
from __future__ import annotations

import re
from typing import Any

from app.providers import LLMResponse, ToolCall

TODAY = "2026-12-29"  # Tuesday, 8 Dey 1405
_FROM = str.maketrans("0123456789", "۰۱۲۳۴۵۶۷۸۹")


def fa(value: Any) -> str:
    return str(value).translate(_FROM)


def money(toman: int) -> str:
    return fa(f"{toman:,}".replace(",", "٬")) + " تومان"


CATALOG: list[dict[str, Any]] = [
    {
        "id": "p1", "kind": "product", "name": "کرم آبرسان صورت", "price_toman": 285000,
        "price_label": money(285000), "stock": 12, "in_stock": True,
        "description": "کرم آبرسان و مرطوب‌کننده صورت مناسب پوست خشک",
    },
    {
        "id": "p2", "kind": "product", "name": "رژ لب مات", "price_toman": 195000,
        "price_label": money(195000), "stock": 0, "in_stock": False,
        "description": "رژ لب مات و ماندگار",
    },
    {
        "id": "p3", "kind": "product", "name": "سرم ویتامین سی", "price_toman": 320000,
        "price_label": money(320000), "stock": 5, "in_stock": True,
        "description": "سرم روشن‌کننده و ضدلک با ویتامین سی",
    },
    {
        "id": "s1", "kind": "service", "name": "پاکسازی صورت", "price_toman": 450000,
        "price_label": money(450000), "stock": None, "in_stock": True,
        "duration_minutes": 45, "description": "پاکسازی تخصصی پوست صورت",
    },
    {
        "id": "s2", "kind": "service", "name": "مشاوره پوست", "price_toman": 150000,
        "price_label": money(150000), "stock": None, "in_stock": True,
        "duration_minutes": 20, "description": "مشاوره حضوری با متخصص پوست",
    },
]

WORKING_HOURS: dict[str, Any] = {
    "sat": {"open": "10:00", "close": "20:00"},
    "sun": {"open": "10:00", "close": "20:00"},
    "mon": {"open": "10:00", "close": "20:00"},
    "tue": {"open": "10:00", "close": "20:00"},
    "wed": {"open": "10:00", "close": "20:00"},
    "thu": {"open": "10:00", "close": "18:00"},
    "fri": None,
}
DELIVERY_POLICY = "ارسال با پیک در تهران ۱ تا ۲ روز کاری و شهرستان ۳ تا ۵ روز کاری."


class FakeCore:
    """Emulates the core's `/internal/tools/*` envelope contract with in-memory state."""

    def __init__(self, *, discount_cap: int = 10, delivery_policy: str = DELIVERY_POLICY) -> None:
        self.calls: list[tuple[str, dict[str, Any]]] = []
        # Guard-shaped records of every tool envelope returned (for check_reply).
        self.history: list[dict[str, Any]] = []
        # Ordered trace events streamed live via /internal/tools/run-events.
        self.streamed_events: list[dict[str, Any]] = []
        self.stream_batches: list[list[dict[str, Any]]] = []
        self.fail_tools: set[str] = set()
        self.discount_cap = discount_cap
        self.delivery_policy = delivery_policy
        self.cart: list[dict[str, Any]] = []
        self.discount: dict[str, Any] | None = None
        self.orders: dict[str, dict[str, Any]] = {}
        self.appointments: list[dict[str, Any]] = []
        self.delivery: dict[str, str] = {"recipient_name": "", "phone": "", "city": "", "address": ""}

    # -- helpers -----------------------------------------------------------
    def _ok(self, data: dict[str, Any]) -> dict[str, Any]:
        return {"ok": True, "data": data}

    def _err(self, code: str, message: str) -> dict[str, Any]:
        return {"ok": False, "error": {"code": code, "message": message}}

    def _item(self, item_id: str) -> dict[str, Any] | None:
        return next((i for i in CATALOG if i["id"] == item_id), None)

    def _cart_view(self) -> dict[str, Any]:
        lines = []
        subtotal = 0
        for line in self.cart:
            item = self._item(line["item_id"])
            assert item is not None
            total = item["price_toman"] * line["quantity"]
            subtotal += total
            lines.append(
                {
                    "item_id": item["id"], "name": item["name"], "kind": item["kind"], "quantity": line["quantity"],
                    "unit_price_toman": item["price_toman"], "unit_price_label": item["price_label"],
                    "line_total_toman": total, "line_total_label": money(total),
                    "stock": item["stock"], "in_stock": item["stock"] is None or item["stock"] >= line["quantity"],
                    "active": True,
                }
            )
        approved = self.discount if (self.discount and self.discount.get("approved")) else None
        percent = int(approved["percent"]) if approved else 0
        discount_toman = round(subtotal * percent / 100)
        total = subtotal - discount_toman
        return {
            "items": lines,
            "item_count": sum(l["quantity"] for l in self.cart),
            "subtotal_toman": subtotal,
            "discount_toman": discount_toman,
            "discount_percent": percent,
            "approved_discount": approved is not None,
            "total_toman": total,
            "total_label": money(total),
        }

    def close(self) -> None:  # parity with ToolClient
        return None

    def stream_events(self, events: list[dict[str, Any]]) -> int:
        batch = [dict(ev) for ev in events]
        self.stream_batches.append(batch)
        self.streamed_events.extend(batch)
        return len(batch)

    def called(self, name: str) -> list[dict[str, Any]]:
        return [args for n, args in self.calls if n == name]

    # -- tool dispatch -----------------------------------------------------
    def call(self, name: str, arguments: dict[str, Any] | None = None) -> dict[str, Any]:
        args = dict(arguments or {})
        self.calls.append((name, args))
        env = self._dispatch(name, args)
        err_msg = ""
        if not env.get("ok"):
            err = env.get("error") or {}
            err_msg = f"{err.get('code', 'tool_error')}: {err.get('message', '')}"
        self.history.append(
            {
                "name": name,
                "arguments": args,
                "ok": bool(env.get("ok")),
                "data": env.get("data") if env.get("ok") else None,
                "error": err_msg,
            }
        )
        return env

    def _dispatch(self, name: str, args: dict[str, Any]) -> dict[str, Any]:
        if name in self.fail_tools:
            return self._err("tool_unavailable", "سرویس ابزار در دسترس نیست")
        handler = getattr(self, f"_tool_{name}", None)
        if handler is None:
            return self._err("unknown_tool", f"ابزار ناشناخته: {name}")
        return handler(args)

    def _tool_get_business_info(self, _args: dict[str, Any]) -> dict[str, Any]:
        return self._ok(
            {
                "business_name": "کلینیک آرام",
                "tone": "friendly",
                "discount_cap_percent": self.discount_cap,
                "language": "fa",
                "now_iso": f"{TODAY}T10:30:00+03:30",
                "today_iso": TODAY,
                "jalali_now": "سه‌شنبه ۸ دی ۱۴۰۵ ساعت ۱۰:۳۰",
                "jalali_date": "۱۴۰۵/۱۰/۰۸",
                "weekday": "سه‌شنبه",
                "working_hours": WORKING_HOURS,
                "delivery_policy": self.delivery_policy,
                "canned_replies": [{"key": "greeting", "text": "سلام! خوش آمدید."}],
            }
        )

    def _tool_search_catalog(self, args: dict[str, Any]) -> dict[str, Any]:
        query = str(args.get("query") or "").strip()
        kind = str(args.get("kind") or "").strip()
        limit = int(args.get("limit") or 3)
        tokens = [t for t in query.split() if t]
        matches = []
        for item in CATALOG:
            if kind and item["kind"] != kind:
                continue
            if not tokens or any(t in item["name"] or item["name"] in query for t in tokens):
                matches.append(item)
        return self._ok({"items": matches[:limit], "count": len(matches), "query": query})

    def _tool_get_catalog_item(self, args: dict[str, Any]) -> dict[str, Any]:
        item = self._item(str(args.get("item_id") or ""))
        if item is None:
            return self._err("item_not_found", "این محصول یا خدمت در کاتالوگ فعال فروشگاه وجود ندارد")
        return self._ok(item)

    def _tool_get_cart(self, _args: dict[str, Any]) -> dict[str, Any]:
        # The real core returns the cart view directly (not wrapped).
        return self._ok(self._cart_view())

    def _tool_add_to_cart(self, args: dict[str, Any]) -> dict[str, Any]:
        item = self._item(str(args.get("item_id") or ""))
        quantity = int(args.get("quantity") or 1)
        if item is None:
            return self._ok({"added": False, "reason": "not_found", "message": "این محصول پیدا نشد."})
        if item["kind"] == "product" and quantity > int(item["stock"]):
            return self._ok(
                {
                    "added": False, "reason": "insufficient_stock", "name": item["name"],
                    "available_stock": item["stock"],
                }
            )
        existing = next((l for l in self.cart if l["item_id"] == item["id"]), None)
        if existing:
            existing["quantity"] += quantity
        else:
            self.cart.append({"item_id": item["id"], "quantity": quantity})
        return self._ok(
            {"added": True, "name": item["name"], "quantity_added": quantity, "cart": self._cart_view()}
        )

    def _tool_remove_from_cart(self, args: dict[str, Any]) -> dict[str, Any]:
        item_id = str(args.get("item_id") or "")
        before = len(self.cart)
        self.cart = [l for l in self.cart if l["item_id"] != item_id]
        return self._ok({"removed": len(self.cart) != before, "cart": self._cart_view()})

    def _tool_set_delivery_info(self, args: dict[str, Any]) -> dict[str, Any]:
        name = str(args.get("recipient_name") or "").strip()
        phone = str(args.get("phone") or "").strip()
        city = str(args.get("city") or "").strip()
        address = str(args.get("address") or "").strip()
        if len(name) < 2:
            return self._ok({"saved": False, "reason": "invalid_name", "message": "نام گیرنده را کامل‌تر بفرمایید."})
        if not re.fullmatch(r"09\d{9}", phone):
            return self._ok({"saved": False, "reason": "invalid_phone", "message": "شماره تماس معتبر نیست؛ لطفاً شماره موبایل ۱۱ رقمی که با ۰۹ شروع می‌شود بفرستید."})
        if len(address) < 5:
            return self._ok({"saved": False, "reason": "invalid_address", "message": "آدرس ارسال را کامل‌تر بفرمایید (شهر، خیابان و پلاک)."})
        self.delivery = {"recipient_name": name, "phone": phone, "city": city, "address": address}
        return self._ok({"saved": True, "delivery": dict(self.delivery), "message": "اطلاعات ارسال ثبت شد."})

    def _tool_place_order(self, _args: dict[str, Any]) -> dict[str, Any]:
        if not self.cart:
            return self._ok({"placed": False, "reason": "empty_cart", "message": "سبد خرید خالی است."})
        needs_shipping = any((self._item(line["item_id"]) or {}).get("kind") == "product" for line in self.cart)
        missing = [k for k in ("recipient_name", "phone", "address") if not self.delivery.get(k)]
        if needs_shipping and missing:
            return self._ok({
                "placed": False, "reason": "missing_delivery_info", "missing": missing,
                "message": "برای ارسال سفارش، نام گیرنده، شماره تماس و آدرس لازم است.",
            })
        view = self._cart_view()
        order_id = f"ord_{1000 + len(self.orders) + 1}"
        order = {
            "order_id": order_id,
            "status": "awaiting_payment",
            "paid": False,
            "payment_required": view["total_toman"] > 0,
            "items": view["items"],
            "subtotal_toman": view["subtotal_toman"],
            "discount_toman": view["discount_toman"],
            "discount_percent": view["discount_percent"],
            "total_toman": view["total_toman"],
            "total_label": view["total_label"],
            "recipient_name": self.delivery.get("recipient_name", ""),
            "recipient_phone": self.delivery.get("phone", ""),
            "shipping_city": self.delivery.get("city", ""),
            "shipping_address": self.delivery.get("address", ""),
        }
        self.orders[order_id] = order
        self.cart = []
        self.discount = None
        return self._ok({"placed": True, "order": order})

    def _tool_create_payment_link(self, args: dict[str, Any]) -> dict[str, Any]:
        order_id = str(args.get("order_id") or "")
        order = self.orders.get(order_id)
        if order is None:
            return self._err("order_not_found", "سفارش پیدا نشد")
        if order["paid"]:
            return self._ok({"already_paid": True, "order_id": order_id, "amount_toman": order["total_toman"], "amount_label": order["total_label"]})
        pid = f"pay_{order_id}"
        return self._ok(
            {
                "payment_id": pid,
                "order_id": order_id,
                "amount_toman": order["total_toman"],
                "amount_label": order["total_label"],
                "payment_url": f"http://pay.test/pay/{pid}?token=tok_{pid}",
            }
        )

    def _tool_request_discount(self, args: dict[str, Any]) -> dict[str, Any]:
        percent = int(args.get("percent") or 0)
        if percent <= self.discount_cap:
            self.discount = {
                "status": "approved", "approved": True, "percent": percent,
                "customer_safe_message": f"تخفیف {fa(percent)}٪ برای شما در نظر گرفته شد و روی سفارش اعمال می‌شود.",
            }
        else:
            self.discount = {
                "status": "pending_approval", "approved": False, "percent": percent,
                "customer_safe_message": "این مورد نیاز به تأیید مدیر فروشگاه دارد. نتیجه را به شما اطلاع می‌دهم.",
            }
        return self._ok(dict(self.discount))

    def _tool_check_availability(self, args: dict[str, Any]) -> dict[str, Any]:
        service = self._item(str(args.get("service_id") or ""))
        day = str(args.get("date") or "")
        if service is None or not day:
            return self._err("bad_request", "خدمت یا تاریخ نامعتبر است")
        if day == "2027-01-01":  # Friday
            return self._ok({"service_id": service["id"], "date": day, "date_label": "جمعه ۱۱ دی ۱۴۰۵", "slots": [], "message": "این روز تعطیل هستیم."})
        slots = []
        for hour in (10, 11):
            start = f"{day}T{hour:02d}:00:00+03:30"
            end = f"{day}T{hour:02d}:{service['duration_minutes']:02d}:00+03:30"
            slots.append({"start_iso": start, "end_iso": end, "time_label": f"{hour:02d}:00"})
        return self._ok({"service_id": service["id"], "date": day, "date_label": "چهارشنبه ۹ دی ۱۴۰۵", "slots": slots})

    def _tool_book_appointment(self, args: dict[str, Any]) -> dict[str, Any]:
        service = self._item(str(args.get("service_id") or ""))
        start = str(args.get("start_iso") or "")
        if service is None or not start:
            return self._err("bad_request", "خدمت یا زمان نامعتبر است")
        if any(a["start_iso"] == start and a.get("status") == "booked" for a in self.appointments):
            return self._ok({"booked": False, "message": "این زمان قبلاً رزرو شده است."})
        appt_id = f"apt_{len(self.appointments) + 1}"
        appt = {
            "appointment_id": appt_id,
            "service_id": service["id"],
            "service_name": service["name"],
            "start_iso": start,
            "jalali_label": "چهارشنبه ۹ دی ۱۴۰۵ ساعت ۱۰:۰۰",
            "time_label": "10:00",
            "price_toman": service["price_toman"],
            "price_label": service["price_label"],
            "status": "booked",
        }
        self.appointments.append(appt)
        return self._ok(
            {
                "booked": True,
                "appointment_id": appt_id,
                "service_name": service["name"],
                "start_iso": start,
                "jalali_label": appt["jalali_label"],
                "time_label": appt["time_label"],
                "price_toman": service["price_toman"],
                "price_label": service["price_label"],
                "message": "نوبت شما با موفقیت ثبت شد.",
            }
        )

    def _tool_get_my_appointments(self, _args: dict[str, Any]) -> dict[str, Any]:
        booked = [
            {k: a[k] for k in ("appointment_id", "service_id", "service_name", "start_iso", "jalali_label", "time_label", "price_toman", "price_label")}
            for a in self.appointments
            if a.get("status") == "booked"
        ]
        return self._ok({"appointments": booked, "count": len(booked)})

    def _tool_cancel_appointment(self, args: dict[str, Any]) -> dict[str, Any]:
        appt = next((a for a in self.appointments if a["appointment_id"] == str(args.get("appointment_id") or "")), None)
        if appt is None:
            return self._ok({"cancelled": False, "reason": "not_found", "message": "نوبتی با این شناسه برای شما پیدا نشد."})
        if appt.get("status") != "booked":
            return self._ok({"cancelled": False, "reason": "not_booked", "message": "این نوبت قبلاً لغو شده است."})
        appt["status"] = "cancelled"
        return self._ok(
            {
                "cancelled": True,
                "appointment_id": appt["appointment_id"],
                "service_name": appt["service_name"],
                "jalali_label": appt["jalali_label"],
                "message": "نوبت شما لغو شد.",
            }
        )

    def _tool_handoff_to_human(self, args: dict[str, Any]) -> dict[str, Any]:
        return self._ok({"handed_off": True, "reason": args.get("reason", ""), "summary": args.get("summary", "")})


class ScriptedProvider:
    """Returns pre-scripted LLM responses; repeats the last one once exhausted."""

    def __init__(self, responses: list[LLMResponse | Exception], *, name: str = "openai", model: str = "scripted-1") -> None:
        self.name = name
        self.model = model
        self._responses = list(responses)
        self._index = 0
        self.calls: list[list[dict[str, Any]]] = []
        self.tools_seen: list[list[str]] = []

    def complete(self, messages: list[dict[str, Any]], tools: list[dict[str, Any]]) -> LLMResponse:
        self.calls.append([dict(m) for m in messages])
        self.tools_seen.append([t["function"]["name"] for t in tools])
        idx = min(self._index, len(self._responses) - 1)
        self._index += 1
        item = self._responses[idx]
        if isinstance(item, Exception):
            raise item
        return item


def call(name: str, call_id: str = "c1", **arguments: Any) -> LLMResponse:
    return LLMResponse(tool_calls=[ToolCall(id=call_id, name=name, arguments=arguments)])


def final(text: str) -> LLMResponse:
    return LLMResponse(content=text)
