"""LLM providers: OpenAI-compatible tool calling plus a deterministic Persian/
Finglish rules provider used for offline demos, CI tests and evals."""
from __future__ import annotations

import json
import re
import uuid
from dataclasses import dataclass, field
from datetime import date, timedelta
from typing import Any, Protocol

import httpx

from .config import Settings


class ProviderError(Exception):
    """Raised when the upstream model fails or returns an unusable response."""


@dataclass
class ToolCall:
    id: str
    name: str
    arguments: dict[str, Any] = field(default_factory=dict)


@dataclass
class LLMResponse:
    content: str = ""
    tool_calls: list[ToolCall] = field(default_factory=list)
    usage: dict[str, float] = field(default_factory=dict)


class LLMProvider(Protocol):
    name: str
    model: str

    def complete(self, messages: list[dict[str, Any]], tools: list[dict[str, Any]]) -> LLMResponse: ...


def _wire_messages(messages: list[dict[str, Any]]) -> list[dict[str, Any]]:
    """Copy messages into the strict OpenAI Chat Completions wire format.

    Internal tool-result messages carry the tool name (the deterministic mock
    policy reads it), but the schema only defines role/content/tool_call_id for
    role="tool"; strict OpenAI-compatible servers (e.g. vLLM deployments)
    reject the extra "name" field with HTTP 400.
    """
    wire: list[dict[str, Any]] = []
    for m in messages:
        if m.get("role") == "tool" and "name" in m:
            wire.append({k: v for k, v in m.items() if k != "name"})
        else:
            wire.append(m)
    return wire


class OpenAICompatibleProvider:
    """Works with OpenAI, OpenRouter, Aval AI, Ollama's OpenAI endpoint, etc."""

    name = "openai"
    def __init__(self, settings: Settings, http_client: httpx.Client | None = None) -> None:
        self.settings = settings
        self.model = settings.llm_model
        self._owns_client = http_client is None
        # retries=0: one HTTP attempt per call. The orchestrator turns a
        # ProviderError into an immediate handoff instead of retrying, so a
        # slow or rate-limited provider is never hit twice for one message.
        self._client = http_client or httpx.Client(
            timeout=settings.llm_timeout_seconds, transport=httpx.HTTPTransport(retries=0)
        )

    def close(self) -> None:
        if self._owns_client:
            self._client.close()

    def complete(self, messages: list[dict[str, Any]], tools: list[dict[str, Any]]) -> LLMResponse:
        payload: dict[str, Any] = {
            "model": self.model,
            "messages": _wire_messages(messages),
            "temperature": self.settings.llm_temperature,
        }
        # The repair turn sends no tools at all; omitting the key keeps the
        # payload small and works with providers that reject an empty list.
        if tools:
            payload["tools"] = tools
            payload["tool_choice"] = "auto"
        headers = {"Content-Type": "application/json"}
        if self.settings.llm_api_key:
            headers["Authorization"] = f"Bearer {self.settings.llm_api_key}"
        try:
            resp = self._client.post(f"{self.settings.llm_base_url}/chat/completions", headers=headers, json=payload)
        except httpx.TimeoutException as exc:
            raise ProviderError("llm request timed out") from exc
        except httpx.HTTPError as exc:
            detail = str(exc)[:200]
            raise ProviderError(f"llm transport error: {exc.__class__.__name__}: {detail}" if detail else f"llm transport error: {exc.__class__.__name__}") from exc
        if resp.status_code >= 400:
            raise ProviderError(f"llm returned HTTP {resp.status_code}: {resp.text[:300]}")
        try:
            body = resp.json()
            message = body["choices"][0]["message"]
        except (ValueError, KeyError, IndexError, TypeError) as exc:
            raise ProviderError("llm returned an invalid chat completion") from exc
        content = message.get("content") or ""
        calls: list[ToolCall] = []
        for raw_call in message.get("tool_calls") or []:
            fn = raw_call.get("function") or {}
            name = fn.get("name") or ""
            raw_args = fn.get("arguments") or "{}"
            try:
                args = json.loads(raw_args) if isinstance(raw_args, str) else raw_args
            except ValueError as exc:
                raise ProviderError(f"llm returned invalid JSON arguments for {name}") from exc
            if not isinstance(args, dict):
                raise ProviderError(f"llm returned non-object arguments for {name}")
            calls.append(ToolCall(id=str(raw_call.get("id") or f"call_{uuid.uuid4().hex[:10]}"), name=name, arguments=args))
        usage: dict[str, float] = {}
        for key, value in (body.get("usage") or {}).items():
            if isinstance(value, (int, float)) and not isinstance(value, bool):
                usage[str(key)] = float(value)
        return LLMResponse(content=content, tool_calls=calls, usage=usage)


# --- deterministic Persian / Finglish provider ------------------------------

_DIGITS = str.maketrans("۰۱۲۳۴۵۶۷۸۹٠١٢٣٤٥٦٧٨٩", "01234567890123456789")
_AR = str.maketrans({"ي": "ی", "ك": "ک", "ة": "ه", "ۀ": "ه", "أ": "ا", "إ": "ا", "آ": "ا", "ٱ": "ا", "ؤ": "و"})

_FINGLISH: list[tuple[str, str]] = [
    (r"\bhow much\b", "قیمت"),
    (r"\bi want\b", "میخوام"),
    (r"\bi need\b", "میخوام"),
    (r"\bdo you have\b", "موجود دارید"),
    (r"\bworking hours\b", "ساعت کاری"),
    (r"\bvitamin c\b", "ویتامین سی"),
    (r"\bhello\b|\bhi\b", "سلام"),
    (r"\bsalam\b|\bslm\b", "سلام"),
    (r"\bqimat\b|\bgheymat\b|\bgheimat\b|\bghimat\b|\bgimat\b|\bprice\b", "قیمت"),
    (r"\bchand\b|\bchande\b|\bcheghadr\b|\bcheqadr\b|\bchghadr\b|\bcheghadre\b", "چنده"),
    (r"\bmojood\b|\bmojud\b|\bmowjud\b|\bavailable\b", "موجود"),
    (r"\bmojoodi\b|\bmojudi\b", "موجودی"),
    (r"\bhast\b|\bdarid\b|\bdarin\b|\bdari\b", "دارید"),
    (r"\bmikham\b|\bmi kham\b|\bmikhaham\b|\bkharam\b|\bkharid\b", "میخوام"),
    (r"\bsefaresh\b|\bsefares\b|\bsifaresh\b|\border\b", "سفارش"),
    (r"\bpardakht\b|\bpardakhat\b|\bpay\b|\bpayment\b", "پرداخت"),
    (r"\btakhfif\b|\btakhfif\b|\bdiscount\b|\boff\b", "تخفیف"),
    (r"\bdarsad\b|\bpercent\b", "درصد"),
    (r"\bnobat\b|\bnowbat\b|\bappointment\b", "نوبت"),
    (r"\bnobat haye man\b|\bnobatam\b|\bmy appointments\b", "نوبت های من"),
    (r"\bcancel\b|\bkonsel\b", "کنسل"),
    (r"\brezerv\b|\breserve\b|\brezerve\b|\bbooking\b|\bbook\b", "رزرو"),
    (r"\bvaght\b|\bvaqt\b", "وقت"),
    (r"\bfarda\b", "فردا"),
    (r"\bpas farda\b|\bpasfarda\b", "پس فردا"),
    (r"\bemrooz\b|\bemruz\b", "امروز"),
    (r"\bensan\b|\boperator\b|\bhuman\b|\badmin\b|\bsupport\b", "پشتیبان"),
    (r"\bmodir\b", "مدیر"),
    (r"\bhazf\b|\bremove\b|\bdelete\b", "حذف"),
    (r"\badd\b", "اضافه"),
    (r"\bcart\b|\bsabad\b", "سبد"),
    (r"\bkerem\b|\bkrem\b|\bcream\b", "کرم"),
    (r"\babresan\b|\babresaan\b|\babresaan\b", "ابرسان"),  # normalized alef, same as Persian input
    (r"\bmoisturizer\b", "مرطوب"),
    (r"\bserum\b", "سرم"),
    (r"\bshampoo\b|\bshampo\b", "شامپو"),
    (r"\bmask\b", "ماسک"),
    (r"\bperfume\b|\batar\b", "عطر"),
    (r"\brose\b", "گل رز"),
    (r"\blipstick\b", "رژ لب"),
    (r"\bcleansing\b|\bfacial\b|\bclean\b|\bpak\s?sazi\b", "پاکسازی"),
    (r"\bsoorat\b|\bsurat\b", "صورت"),
    (r"\bkhali\b|\bkhalee\b", "خالی"),
    (r"\bbaraye\b|\bbara\s?ye\b", "برای"),
    (r"\bnahayi\b|\bfinal\b", "نهایی"),
    (r"\bezafe\b", "اضافه"),
    (r"\bkon\b", "کن"),
    (r"\bro\b", "رو"),
    (r"\bbe\b", "به"),
    (r"\bva\b", "و"),
    (r"\bnail\b", "ناخن"),
    (r"\bbrow\b|\beyebrow\b", "ابرو"),
    (r"\bconsult\b|\bconsultation\b", "مشاوره"),
    (r"\bdelivery\b|\bshipping\b", "ارسال"),
    (r"\byekshanbe\b", "یکشنبه"),
    (r"\bdoshanbe\b|\bdo shanbe\b", "دوشنبه"),
    (r"\bseshanbe\b|\bse shanbe\b", "سه شنبه"),
    (r"\bchaharshanbe\b|\bchahar shanbe\b", "چهارشنبه"),
    (r"\bpanjshanbe\b|\bpanj shanbe\b", "پنجشنبه"),
    (r"\bshanbe\b", "شنبه"),
    (r"\bjomeh\b|\bjome\b", "جمعه"),
    (r"\bdo\b", "2"),
    (r"\bse\b", "3"),
    (r"\bchahar\b", "4"),
    (r"\bpanj\b", "5"),
    (r"\byek\b", "1"),
    (r"\bta\b", "تا"),
]

_STOPWORDS = {
    "سلام", "درود", "وقت", "بخیر", "روز", "شب", "صبح", "ظهر", "عصر", "لطفا", "لطفاً", "میشه", "میشود", "ببخشید",
    "خوبی", "خوبید", "چطوری", "چطور", "کمک", "کن", "کنید", "کنی", "کنم", "کنیم", "قیمت", "قیمتش", "چند", "چنده",
    "چقدر", "چقدره", "هزینه", "موجودی", "موجود", "موجوده", "هست", "هستش", "هستند", "است", "هستین", "دارید", "دارین",
    "داری", "داره", "میخوام", "میخواستم", "بخرم", "بخر", "خرید", "اضافه", "سبد", "سفارش", "بده", "بدید", "بدین",
    "بدهید", "بدی", "ثبت", "ثبتش", "نهایی", "پرداخت", "لینک", "تخفیف", "تخفیفی", "درصد", "نوبت", "رزرو", "رزروی",
    "خالی", "آزاد", "ساعت", "ساعات", "کاری", "باز", "بازید", "تعطیل", "امروز", "فردا", "پس", "برای", "از", "تا", "در",
    "با", "به", "رو", "را", "و", "یا", "یه", "یک", "عدد", "دونه", "دانه", "جلد", "محصول", "محصولات", "چی", "چیز",
    "چیزی", "برام", "برامون", "این", "اون", "اونو", "آن", "ان", "مدل", "نوع", "خدمات", "خدمت", "فروشگاه", "وب",
    "سایت", "ممنون", "مرسی", "بفرست", "بفرستید", "بدهید", "میدید", "میدین", "چیه", "کدوم", "کدام", "چندتا", "باشه",
    "حتما", "الان", "فوری", "خیلی", "هم", "دیگه", "دیگر", "مورد", "حدود", "فقط", "همین", "ببینم", "بگید", "بگو",
    "بفرمایید", "بفرمائید", "میخوایم", "میخواد", "بخوام", "بخوایم", "دارین", "وقت", "بخیر", "پشتیبان", "اپراتور",
    "انسان", "کارشناس", "مدیر", "شکایت", "لطفن", "اگر", "اگه", "چه", "کدوم", "کدام", "بفرست", "بفرستین",
}

_WEEKDAYS = {
    "یکشنبه": ("یکشنبه", 1), "دوشنبه": ("دوشنبه", 2), "سه شنبه": ("سه‌شنبه", 3), "سه‌شنبه": ("سه‌شنبه", 3),
    "چهارشنبه": ("چهارشنبه", 4), "پنجشنبه": ("پنجشنبه", 5), "پنج شنبه": ("پنجشنبه", 5),
    "جمعه": ("جمعه", 6), "شنبه": ("شنبه", 0),
}
# Python date.weekday(): Mon=0..Sun=6; map Persian day index (Sat=0..Fri=6) to Python weekday.
_PERSIAN_TO_PY = {0: 5, 1: 6, 2: 0, 3: 1, 4: 2, 5: 3, 6: 4}


def _fa_digits(value: Any) -> str:
    return str(value).translate(str.maketrans("0123456789", "۰۱۲۳۴۵۶۷۸۹"))


def normalize_text(text: str) -> str:
    t = str(text).translate(_DIGITS).translate(_AR).lower()
    t = re.sub(r"[\u200c\u200e\u200f]", " ", t)
    for pattern, repl in _FINGLISH:
        t = re.sub(pattern, repl, t)
    t = re.sub(r"[؟?!.,،؛;:()\[\]{}\"'«»]", " ", t)
    t = re.sub(r"\s+", " ", t).strip()
    return t


def _has(norm: str, words: list[str] | tuple[str, ...]) -> bool:
    for w in words:
        if re.search(r"[a-z]", w):
            if re.search(r"(?<![a-z])" + re.escape(w) + r"(?![a-z])", norm):
                return True
        elif w in norm:
            return True
    return False


def parse_percent(norm: str) -> int | None:
    m = re.search(r"(\d+)\s*(?:درصد|٪|%)", norm)
    if m:
        return int(m.group(1))
    return None


def parse_quantity(norm: str) -> int:
    m = re.search(r"(\d+)\s*(?:تا|عدد|دونه|دانه|جلد)", norm)
    if m and len(m.group(1)) <= 4:
        return max(1, int(m.group(1)))
    if parse_phone(norm):
        # A message carrying a phone number is delivery info: stray digits are
        # house numbers or postal codes, not quantities.
        return 1
    for m2 in re.finditer(r"(\d+)", norm):
        # Phone numbers and long ids are not quantities.
        if len(m2.group(1)) > 4:
            continue
        after = norm[m2.end():m2.end() + 12]
        if re.match(r"\s*(?:درصد|٪|%|روز|ساعت|[:/])", after):
            continue
        before = norm[max(0, m2.start() - 8):m2.start()]
        if re.search(r"(?:درصد|٪|%)\s*$", before):
            continue
        return max(1, int(m2.group(1)))
    return 1


def extract_query(norm: str) -> str:
    tokens = []
    for tok in norm.split():
        if not tok or tok in _STOPWORDS:
            continue
        if re.fullmatch(r"\d+", tok):
            continue
        if re.fullmatch(r"\d{4}[/-]\d{1,2}[/-]\d{1,2}", tok):
            continue
        if tok in {"٪", "%"}:
            continue
        tokens.append(tok)
    return " ".join(tokens).strip()


def parse_weekday(norm: str) -> tuple[str, int] | None:
    tokens = norm.split()
    for i, tok in enumerate(tokens):
        if tok == "سه" and i + 1 < len(tokens) and tokens[i + 1] == "شنبه":
            return _WEEKDAYS["سه شنبه"]
        if tok == "پنج" and i + 1 < len(tokens) and tokens[i + 1] == "شنبه":
            return _WEEKDAYS["پنج شنبه"]
        if tok in _WEEKDAYS:
            return _WEEKDAYS[tok]
    return None


def parse_date_request(norm: str) -> dict[str, Any]:
    m = re.search(r"(\d{4}[/-]\d{1,2}[/-]\d{1,2})", norm)
    if m:
        return {"date": m.group(1), "weekday": None, "offset": None}
    wd = parse_weekday(norm)
    if wd:
        return {"date": "", "weekday": wd, "offset": None}
    if "پس فردا" in norm:
        return {"date": "", "weekday": None, "offset": 2}
    if "فردا" in norm:
        return {"date": "tomorrow", "weekday": None, "offset": None}
    if "امروز" in norm:
        return {"date": "today", "weekday": None, "offset": None}
    return {"date": "", "weekday": None, "offset": None}


# --- delivery details (rules policy) ----------------------------------------

_PHONE_RE = re.compile(r"(?<!\d)(?:\+?98|0098|0)?9\d{9}(?!\d)")


def parse_phone(norm: str) -> str:
    """Return the first Iranian mobile number in normalised text as 09xxxxxxxxx."""
    # Customers write numbers with spaces or dashes; drop separators between digits.
    compact = re.sub(r"(?<=\d)[\s\-()]+(?=\d)", "", norm)
    m = _PHONE_RE.search(compact)
    if not m:
        return ""
    digits = re.sub(r"\D", "", m.group(0))
    if digits.startswith("0098"):
        digits = "0" + digits[4:]
    elif digits.startswith("98") and len(digits) == 12:
        digits = "0" + digits[2:]
    elif digits.startswith("9") and len(digits) == 10:
        digits = "0" + digits
    return digits if re.fullmatch(r"09\d{9}", digits) else ""


def pick_appointment(appts: list[dict[str, Any]], norm: str) -> dict[str, Any]:
    """Choose the appointment a message refers to: the only one, or one whose
    service name matches a word in the message; otherwise the earliest."""
    if len(appts) == 1:
        return appts[0]
    words = [w for w in norm.split() if len(w) > 2]
    for a in appts:
        name = str(a.get("service_name") or "")
        if name and (name in norm or any(w in name for w in words)):
            return a
    return appts[0]


def parse_delivery(norm: str) -> dict[str, str]:
    """Extract recipient name, phone, city and address from a normalised message.

    ``norm`` comes from ``normalize_text``, which maps «آ» to «ا», so the
    address marker is matched in its normalised form («ادرس»).
    """
    phone = parse_phone(norm)
    name = ""
    m = re.search(r"به نام\s+(.+?)(?:\s+(?:\+?98|0098|0)?9\d{9}|\s+ادرس|\s+شماره|\s+تلفن|$)", norm)
    if m:
        name = m.group(1).strip()
    if not name:
        name = "مشتری"
    address = ""
    m = re.search(r"ادرس\s+(.+)$", norm)
    if m:
        address = m.group(1)
    else:
        pm = re.search(r"(?:\+?98|0098|0)?9[\d\s\-()]{9,}", norm)
        address = norm[pm.end():] if pm else ""
        address = re.sub(r"^\s*ادرس\s+", "", address)
    address = re.split(r"\s+(?:سفارش|ثبت|پرداخت|لینک|تخفیف)\b", address)[0].strip()
    city = ""
    cm = re.search(r"شهر\s+(\S+)", norm)
    if cm:
        city = cm.group(1).strip()
    return {"recipient_name": name, "phone": phone, "city": city, "address": address}


def _tool_msgs(messages: list[dict[str, Any]], after: int) -> list[tuple[str, dict[str, Any]]]:
    calls: list[tuple[str, dict[str, Any]]] = []
    for m in messages[after + 1:]:
        if m.get("role") != "tool":
            continue
        try:
            env = json.loads(m.get("content") or "{}")
        except (ValueError, TypeError):
            env = {"ok": False, "error": {"code": "invalid_tool_result", "message": "bad tool payload"}}
        if not isinstance(env, dict):
            env = {"ok": False, "error": {"code": "invalid_tool_result", "message": "bad tool payload"}}
        calls.append((str(m.get("name") or ""), env))
    return calls


def _last(calls: list[tuple[str, dict[str, Any]]], name: str) -> dict[str, Any] | None:
    for tool_name, env in reversed(calls):
        if tool_name == name:
            return env
    return None


def _last_data(calls: list[tuple[str, dict[str, Any]]], name: str) -> dict[str, Any] | None:
    env = _last(calls, name)
    if env and env.get("ok") and isinstance(env.get("data"), dict):
        return env["data"]
    return None


class MockProvider:
    """Deterministic Persian/Finglish agent policy.

    It reads the conversation and tool results from the message list exactly
    like a real model would, and only ever calls tools or quotes tool output.
    No external network or API key is needed, which makes demos, tests and CI
    evals reproducible.
    """

    name = "mock"
    model = "foroushyar-rules-v1"

    def _summary(self, current: str, history: list[dict[str, Any]]) -> str:
        parts = [f"پیام فعلی مشتری: «{current.strip()[:300]}»"]
        recent = [m for m in history if m.get("role") in ("user", "assistant") and m.get("content")][-4:]
        if recent:
            lines = [("مشتری" if m["role"] == "user" else "عامل") + f": {str(m.get('content', ''))[:160]}" for m in recent]
            parts.append("پیام‌های اخیر — " + " | ".join(lines))
        parts.append("نیاز به بررسی و پاسخ انسانی.")
        return " ".join(parts)[:1500]

    def complete(self, messages: list[dict[str, Any]], tools: list[dict[str, Any]]) -> LLMResponse:
        user_indices = [i for i, m in enumerate(messages) if m.get("role") == "user"]
        if not user_indices:
            return LLMResponse(content="سلام! چطور می‌توانم کمکتان کنم؟")
        idx = user_indices[-1]
        current = str(messages[idx].get("content") or "")
        history = [m for m in messages[1:idx] if m.get("role") in ("user", "assistant") and m.get("content")]
        calls = _tool_msgs(messages, idx)
        n_calls = len(calls)

        def call(name: str, args: dict[str, Any] | None = None) -> LLMResponse:
            return LLMResponse(tool_calls=[ToolCall(id=f"call_{n_calls + 1}", name=name, arguments=args or {})])

        def final(text: str) -> LLMResponse:
            return LLMResponse(content=text)

        def handoff(reason: str) -> LLMResponse:
            return call("handoff_to_human", {"reason": reason[:400], "summary": self._summary(current, history)})

        # 1) Any failed tool result => fail closed and escalate, never guess.
        failed = next(((n, e) for n, e in calls if not e.get("ok")), None)
        if failed is not None:
            if _last(calls, "handoff_to_human") is None:
                return handoff(f"خطای ابزار {failed[0]}")
            return final("متأسفانه الان نمی‌توانم این اطلاعات را با اطمینان بررسی کنم. گفتگو را به همکارم سپردم تا سریع‌تر کمکتان کند.")
        if _last_data(calls, "handoff_to_human") is not None:
            return final("گفتگو به همکار انسانی سپرده شد. لطفاً چند لحظه صبر کنید؛ همکارم به‌زودی پاسخ می‌دهد.")

        norm = normalize_text(current)
        query = extract_query(norm)
        percent = parse_percent(norm)
        quantity = parse_quantity(norm)
        date_req = parse_date_request(norm)
        phone = parse_phone(norm)

        wants_handoff = _has(norm, ["پشتیبان", "اپراتور", "انسان", "کارشناس", "مدیر", "شکایت", "human", "operator"])
        wants_discount = _has(norm, ["تخفیف", "درصد"]) or percent is not None
        wants_booking = _has(norm, ["نوبت", "رزرو", "appointment"]) or (
            _has(norm, ["خالی", "آزاد"]) and _has(norm, ["ساعت", "زمان", "فردا", "امروز", "پس فردا"])
        )
        wants_remove = _has(norm, ["حذف", "پاک کن", "بردار", "کم کن"])
        wants_add = _has(norm, ["اضافه", "سبد", "بخرم", "میخوام", "میخواستم", "بخر"]) and not wants_remove
        wants_payment = _has(norm, ["پرداخت", "لینک"])
        wants_order = _has(norm, ["سفارش", "ثبت کن", "ثبتش کن", "نهایی", "پرداخت", "لینک"])
        wants_hours = _has(norm, ["ساعت کاری", "ساعات کاری", "ساعت کار", "باز هستید", "بازید", "تعطیل"]) or (
            _has(norm, ["ساعت"]) and _has(norm, ["کاری", "باز"])
        )
        wants_delivery = _has(norm, ["ارسال", "پست", "تحویل"])
        price_query = _has(norm, ["قیمت", "چند", "چنده", "چقدر", "هزینه"])
        stock_query = _has(norm, ["موجود", "موجودی", "هست", "دارید", "دارین"])
        greeting = _has(norm, ["سلام", "درود", "وقت بخیر", "روز بخیر", "شب بخیر"])

        if wants_handoff:
            return handoff("درخواست مشتری برای گفتگو با همکار انسانی")

        # 2) Discounts: only the tool result decides what may be said.
        if wants_discount:
            disc = _last_data(calls, "request_discount")
            if disc is None:
                if percent is None:
                    return final("چند درصد تخفیف مد نظرتان است؟")
                return call("request_discount", {"percent": percent, "reason": current.strip()[:300]})
            if not disc.get("approved"):
                return final(str(disc.get("customer_safe_message") or "این مورد نیاز به تأیید مدیر فروشگاه دارد. نتیجه را به شما اطلاع می‌دهم."))
            if not ((wants_add and query) or (wants_order and not wants_add)):
                return final(str(disc.get("customer_safe_message") or "") + " اگر بخواهید، می‌توانم سفارش را همین حالا ثبت کنم.")

        # 2.5) The customer's own appointments: cancel one, or list them.
        wants_my_appointments = _has(
            norm, ["نوبت های من", "نوبت هایم", "نوبت هام", "نوبت های فعال", "چه نوبت", "نوبت دارم", "رزروهای من", "رزروهام", "رزرو های من"]
        )
        wants_cancel_appointment = _has(norm, ["کنسل", "لغو"]) and _has(norm, ["نوبت", "رزرو"])
        if wants_cancel_appointment:
            listed = _last_data(calls, "get_my_appointments")
            if listed is None:
                return call("get_my_appointments")
            appts = listed.get("appointments") or []
            if not appts:
                return final("نوبت فعالی برای شما پیدا نکردم که لغو شود.")
            chosen = pick_appointment(appts, norm)
            cancelled = _last_data(calls, "cancel_appointment")
            if cancelled is None:
                return call("cancel_appointment", {"appointment_id": chosen["appointment_id"]})
            if cancelled.get("cancelled"):
                return final(
                    f"نوبت شما برای {cancelled.get('service_name', chosen.get('service_name', ''))} در "
                    f"{cancelled.get('jalali_label', chosen.get('jalali_label', ''))} لغو شد. ✅ اگر بخواهید می‌توانید زمان دیگری رزرو کنید."
                )
            return final(str(cancelled.get("message") or "لغو نوبت ممکن نشد."))
        if wants_my_appointments:
            listed = _last_data(calls, "get_my_appointments")
            if listed is None:
                return call("get_my_appointments")
            appts = listed.get("appointments") or []
            if not appts:
                return final("در حال حاضر نوبت فعالی برای شما ثبت نشده است.")
            lines = [f"{a.get('service_name', '')} — {a.get('jalali_label', '')}" for a in appts]
            return final("نوبت‌های فعال شما:\n" + "\n".join(lines))

        # 3) Booking flow (service search -> availability -> booking).
        if wants_booking:
            search = _last_data(calls, "search_catalog")
            if search is None:
                if not query:
                    return final("چه خدمتی را می‌خواهید رزرو کنید؟ مثلاً مشاوره پوست، پاکسازی صورت یا کاشت ناخن.")
                return call("search_catalog", {"query": query, "kind": "service", "limit": 3})
            items = search.get("items") or []
            if not items:
                return final("در حال حاضر خدمتی با این عنوان پیدا نکردم. اگر نام خدمت را دقیق‌تر بفرمایید، بررسی می‌کنم.")
            item = items[0]
            date_arg = str(date_req["date"] or "")
            if date_req["weekday"] is not None or date_req["offset"] is not None:
                biz = _last_data(calls, "get_business_info")
                if biz is None:
                    return call("get_business_info")
                try:
                    today = date.fromisoformat(str(biz.get("today_iso")))
                except ValueError:
                    return handoff("تاریخ امروز از ابزار دریافت نشد")
                if date_req["weekday"] is not None:
                    name_fa, p_index = date_req["weekday"]
                    target_py = _PERSIAN_TO_PY[p_index]
                    delta = (target_py - today.weekday()) % 7
                else:
                    delta = int(date_req["offset"])
                date_arg = (today + timedelta(days=delta)).isoformat()
            avail = _last_data(calls, "check_availability")
            if avail is None:
                return call("check_availability", {"service_id": item["id"], "date": date_arg})
            slots = avail.get("slots") or []
            if not slots:
                msg = str(avail.get("message") or "برای این روز زمان آزادی باقی نمانده است.")
                return final(f"برای {avail.get('date_label', 'این روز')}: {msg} اگر بخواهید، روز دیگری را بررسی می‌کنم.")
            slot = slots[0]
            booking = _last_data(calls, "book_appointment")
            if booking is None:
                return call("book_appointment", {"service_id": item["id"], "start_iso": slot["start_iso"]})
            if booking.get("booked"):
                return final(
                    f"نوبت شما برای {booking['service_name']} در {booking['jalali_label']} ثبت شد. ✅ "
                    f"هزینه: {booking['price_label']} که در محل پرداخت می‌شود."
                )
            return final(f"متأسفانه این زمان قابل رزرو نبود: {booking.get('message', 'این زمان در دسترس نیست.')} لطفاً زمان دیگری را بفرمایید.")

        # 3.5) Delivery details: a message carrying a mobile number is delivery info.
        if phone:
            saved = _last_data(calls, "set_delivery_info")
            if saved is None:
                return call("set_delivery_info", parse_delivery(norm))
            if not saved.get("saved"):
                return final(str(saved.get("message") or "اطلاعات ارسال کامل نیست؛ لطفاً نام گیرنده، شماره تماس و آدرس را بفرستید."))
            if not (wants_order or wants_payment):
                d = saved.get("delivery") or {}
                return final(
                    f"اطلاعات ارسال ثبت شد ✅ گیرنده: {d.get('recipient_name', '')} — تلفن: {_fa_digits(d.get('phone', ''))} — آدرس: {d.get('address', '')}."
                )
            # The customer also wants to order: continue to the order flow below.

        # 4) Remove from cart.
        if wants_remove:
            search = _last_data(calls, "search_catalog")
            if search is None:
                if not query:
                    return final("کدام محصول را از سبد خرید حذف کنم؟")
                return call("search_catalog", {"query": query, "kind": "product", "limit": 3})
            items = search.get("items") or []
            if not items:
                return final("محصولی با این مشخصات پیدا نکردم.")
            item = items[0]
            removed = _last_data(calls, "remove_from_cart")
            if removed is None:
                return call("remove_from_cart", {"item_id": item["id"]})
            cart = removed.get("cart") or {}
            if removed.get("removed"):
                return final(f"«{item['name']}» از سبد خرید حذف شد. جمع سبد: {cart.get('total_label', '')}.")
            return final("این محصول در سبد خرید شما نبود.")

        # 5) Add to cart (and optionally continue to order/payment).
        if wants_add:
            search = _last_data(calls, "search_catalog")
            if search is None:
                if not query:
                    return final("چه محصولی را می‌خواهید اضافه کنم؟ نام محصول را بفرمایید.")
                return call("search_catalog", {"query": query, "kind": "product", "limit": 3})
            items = search.get("items") or []
            if not items:
                return final("محصولی با این مشخصات پیدا نکردم. اگر نام محصول را دقیق‌تر بفرمایید، بررسی می‌کنم.")
            item = items[0]
            added = _last_data(calls, "add_to_cart")
            if added is None:
                return call("add_to_cart", {"item_id": item["id"], "quantity": quantity})
            if not added.get("added"):
                if added.get("reason") == "insufficient_stock":
                    return final(
                        f"متأسفانه «{added.get('name', item['name'])}» با این تعداد موجود نیست؛ "
                        f"موجودی فعلی: {_fa_digits(added.get('available_stock', 'نامشخص'))} عدد. "
                        "اگر بخواهید می‌توانم تعداد کمتری اضافه کنم."
                    )
                return final(str(added.get("message") or "این مورد قابل افزودن به سبد خرید نیست."))
            cart = added.get("cart") or {}
            text = (
                f"«{added.get('name', item['name'])}» × {_fa_digits(added.get('quantity_added', 1))} به سبد خرید اضافه شد. "
                f"جمع سبد: {cart.get('total_label', '')}."
            )
            if cart.get("approved_discount"):
                text += f" تخفیف {_fa_digits(cart.get('discount_percent', 0))}٪ اعمال شد."
            if not (wants_order or wants_payment):
                return final(text + " برای ثبت سفارش بفرمایید.")
            # else: continue to the order flow below with the same tool history.

        # 6) Order + payment link flow.
        if wants_order or wants_payment:
            cart = _last_data(calls, "get_cart")
            if cart is None:
                return call("get_cart")
            items = cart.get("items") or []
            if not items:
                return final("سبد خرید شما خالی است. اول بفرمایید چه محصولی می‌خواهید تا به سبد اضافه کنم.")
            placed = _last_data(calls, "place_order")
            if placed is not None and not placed.get("placed") and placed.get("reason") == "missing_delivery_info":
                saved = _last_data(calls, "set_delivery_info")
                if saved is not None and saved.get("saved"):
                    return call("place_order")
                if phone and saved is None:
                    return call("set_delivery_info", parse_delivery(norm))
                if saved is not None and not saved.get("saved"):
                    return final(str(saved.get("message") or "اطلاعات ارسال کامل نیست؛ لطفاً نام گیرنده، شماره تماس و آدرس را بفرستید."))
                return final("برای ثبت سفارش کالای فیزیکی، لطفاً نام گیرنده، شماره تماس و آدرس ارسال را بفرمایید.")
            if placed is None:
                return call("place_order")
            if not placed.get("placed"):
                return final(str(placed.get("message") or "ثبت سفارش ممکن نشد. لطفاً دوباره بررسی کنید."))
            order = placed.get("order") or {}
            if order.get("paid") or not order.get("payment_required"):
                return final(f"سفارش شما ثبت و پرداخت شد ✅ مبلغ نهایی: {order.get('total_label', '')}.")
            link = _last_data(calls, "create_payment_link")
            if link is None:
                return call("create_payment_link", {"order_id": order.get("order_id", "")})
            if link.get("payment_url"):
                text = f"سفارش شما ثبت شد ✅\nمبلغ قابل پرداخت: {link.get('amount_label', order.get('total_label', ''))}\n"
                if int(order.get("discount_percent") or 0) > 0:
                    text += f"تخفیف {_fa_digits(order['discount_percent'])}٪ اعمال شد.\n"
                text += f"برای تکمیل پرداخت روی لینک زیر بزنید:\n{link['payment_url']}"
                return final(text)
            if link.get("already_paid"):
                return final("این سفارش قبلاً پرداخت شده است.")
            return final(str(link.get("message") or "ساخت لینک پرداخت ممکن نشد؛ همکارم بررسی می‌کند."))

        # 7) Working hours.
        if wants_hours:
            biz = _last_data(calls, "get_business_info")
            if biz is None:
                return call("get_business_info")
            wh = biz.get("working_hours") or {}
            weekday = str(biz.get("weekday") or "")
            key_map = {"شنبه": "sat", "یکشنبه": "sun", "دوشنبه": "mon", "سه‌شنبه": "tue", "چهارشنبه": "wed", "پنجشنبه": "thu", "جمعه": "fri"}
            day = wh.get(key_map.get(weekday, ""))
            if not day:
                return final(f"امروز ({weekday}) تعطیل هستیم.")
            return final(f"امروز {weekday} از ساعت {_fa_digits(day['open'])} تا {_fa_digits(day['close'])} باز هستیم.")

        # 8) Delivery policy; if the owner has not set one, escalate.
        if wants_delivery:
            biz = _last_data(calls, "get_business_info")
            if biz is None:
                return call("get_business_info")
            policy = str(biz.get("delivery_policy") or "").strip()
            if policy:
                return final(policy)
            return handoff("سوال درباره شرایط ارسال بدون سیاست ثبت‌شده")

        # 9) Catalog search / price / stock.
        if query or price_query or stock_query:
            search = _last_data(calls, "search_catalog")
            if search is None:
                return call("search_catalog", {"query": query, "kind": "", "limit": 3})
            items = search.get("items") or []
            if not items:
                return final("محصول یا خدمتی با این مشخصات پیدا نکردم. اگر نام دقیق‌تری بفرمایید، بررسی می‌کنم.")
            lines = []
            for item in items[:3]:
                if item.get("kind") == "service":
                    lines.append(
                        f"{item['name']}: {item['price_label']} — مدت {_fa_digits(item.get('duration_minutes', 0))} دقیقه (ارائه می‌شود)."
                    )
                else:
                    stock = item.get("stock")
                    if isinstance(stock, int) and stock > 0:
                        lines.append(f"{item['name']}: {item['price_label']} — {_fa_digits(stock)} عدد موجود است.")
                    else:
                        lines.append(f"{item['name']}: {item['price_label']} — فعلاً ناموجود است.")
            intro = f"نتیجه بررسی «{query}»:" if query else "موارد فعال فروشگاه:"
            return final(intro + "\n" + "\n".join(lines))

        if greeting or not query:
            return final("سلام! 👋 خوش آمدید. چطور می‌توانم کمکتان کنم؟ می‌توانم درباره محصولات، قیمت‌ها، موجودی، ثبت سفارش یا رزرو نوبت راهنمایی‌تان کنم.")
        return final("سوال شما را متوجه نشدم. می‌توانید نام محصول یا خدمت مورد نظرتان را بفرمایید؟")


def build_provider(settings: Settings) -> LLMProvider:
    if settings.llm_provider == "openai":
        return OpenAICompatibleProvider(settings)
    return MockProvider()
