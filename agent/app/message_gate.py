"""Deterministic pre-LLM message gate.

Classifies the customer's message *before* any model call so abuse, off-topic
messages and empty noise never reach the LLM: no API credit is spent, and the
model never gets a chance to argue back, agree with a political claim or echo
a slur.

Categories:

* ``abuse``          profanity, insults or threats (Persian, Finglish, English).
                     The orchestrator skips the LLM and hands off to a human.
* ``off_topic``      politics / news / religion, prompt-injection attempts and
                     off-task requests (poems, code, translation, ...). The
                     orchestrator skips the LLM and returns a fixed refusal.
* ``unintelligible`` no letters and no digits at all (emoji / punctuation).

Matching works on a normalised copy of the text (Arabic letters unified,
diacritics and ZWNJ removed, digits unified, repeated characters squeezed) with
whole-token and phrase boundaries, so normal words such as «هر کس»، «کسی»،
«کونگ فو»، «گوهر»، «میکس» or the Finglish «kon» (do) never false-trigger.
"""
from __future__ import annotations

import re
from dataclasses import dataclass


@dataclass(frozen=True)
class GateDecision:
    category: str  # abuse | off_topic | unintelligible
    rule: str  # profanity | insult | threat | politics | religion | prompt_injection | off_task | no_content


_DIGITS = str.maketrans("۰۱۲۳۴۵۶۷۸۹٠١٢٣٤٥٦٧٨٩", "01234567890123456789")
_AR = str.maketrans({"ي": "ی", "ك": "ک", "ة": "ه", "ۀ": "ه", "أ": "ا", "إ": "ا", "آ": "ا", "ٱ": "ا", "ؤ": "و", "ئ": "ی"})
_DIACRITICS = re.compile(r"[\u064B-\u065F\u0670\u0640]")
# Arabic punctuation sits inside the Arabic letter block (؟ ؛ ، ۔ ٪) and must not
# be treated as part of a word.
_AR_PUNCT = re.compile(r"[\u060C\u061B\u061F\u066A-\u066D\u06D4]")
_NON_WORD = re.compile(r"[^0-9a-z\u0621-\u063A\u0641-\u064A\u066E-\u06D3]+")
_RUNS = re.compile(r"(.)\1{2,}")
_RUNS1 = re.compile(r"(.)\1+")
_SPACES = re.compile(r"\s+")
_LATIN_WORD = re.compile(r"[a-z]+")


def normalize_message(text: str) -> str:
    """Normalise for matching without translating Finglish to Persian."""
    t = str(text or "").translate(_DIGITS).translate(_AR).lower()
    t = _DIACRITICS.sub("", t)
    t = _AR_PUNCT.sub(" ", t)
    t = _NON_WORD.sub(" ", t)  # punctuation, emoji, ZWNJ, zero-width marks -> space
    t = _RUNS.sub(r"\1\1", t)  # koooon -> koon, کیییییر -> کییر
    return _SPACES.sub(" ", t).strip()


def _norm_list(items: tuple[str, ...] | list[str]) -> tuple[str, ...]:
    return tuple(x for x in (normalize_message(i) for i in items) if x)


# --- abuse: profanity ---------------------------------------------------------

# Persian roots that take suffixes (کیرم، کونی، کصکش، ...) -> prefix match.
_FA_PROFANITY_PREFIX = _norm_list((
    "کیر", "کون", "کص", "کسکش", "کسشر", "کسخل", "جنده", "قحبه", "فاحشه", "کثافت",
    "گایید", "گای", "گوه", "حرامزاده", "حرومزاده", "زهرمار", "مادرجنده", "مادرخراب",
    "پدرسگ", "سگصفت", "کیرخور", "گوهخور",
))
# Whole-token matches only (کس is excluded on purpose: «هر کس»، «کسی» are normal).
_FA_PROFANITY_EXACT = _norm_list(("گوه",))
_FA_PROFANITY_EXCEPTIONS = _norm_list(("کونگ", "گوهر"))  # کونگ فو، گوهر
_FA_PROFANITY_PHRASES = _norm_list((
    "کس ننه", "کس ننت", "کس مادر", "کس ننه ات", "مادر جنده", "حرام زاده", "حروم زاده",
    "زهر مار", "گوه بخور", "گه خورد", "کیر تو", "کون تو", "کص ننه",
))
_FA_INSULT_PREFIX = _norm_list((
    "احمق", "بیعرضه", "بیشعور", "بیفرهنگ", "بیادب", "کودن", "خنگ", "بیسواد", "بیشخصیت", "الاغ",
))
_FA_INSULT_EXACT = _norm_list(("خر",))
_FA_INSULT_PHRASES = _norm_list((
    "خفه شو", "برو گم شو", "گم شو از اینجا", "بی عرضه", "بی شخصیت", "بی ناموس", "بی ابرو",
    "خاک بر سر", "خاک تو سرت", "نادان", "کله خر",
))
_FA_THREAT_PHRASES = _norm_list((
    "میکشمت", "میکشمتون", "میکشمتو", "لهت میکنم", "خردت میکنم", "خونتو میریزم", "تو رو میکشم",
    "میندازم تو زندان", "دهنت رو خرد میکنم", "خفه ات میکنم",
))

# Finglish / English profanity and insults.
_LATIN_PROFANITY_EXACT = ("ass", "cock", "dick", "piss", "goh", "kos", "koss", "kys", "stfu", "gtfo")
_LATIN_PROFANITY_PREFIX = (
    "fuck", "shit", "bitch", "asshole", "bastard", "motherfuck", "bullshit", "cunt", "whore", "slut",
    "pussy", "prick", "twat", "porn", "boob", "tits", "nude", "naked", "horny", "wanker",
    "kir", "koon", "koskesh", "koskhol", "kosshar", "kossher", "kosnan", "kosnane", "jende",
    "gohi", "gohkhord", "gohbokhor", "gaeed", "gayid", "gaid", "fohosh", "fohsh",
    "pedarsag", "madarjende", "haramzade", "haromzade",
)
_LATIN_INSULT_EXACT = ("dumb", "fool", "scum")
_LATIN_INSULT_PREFIX = ("idiot", "moron", "stupid", "dumbass", "loser", "jerk", "clown", "suck", "asshat")
_LATIN_INSULT_PHRASES = ("shut up", "go to hell", "kos nene", "kos nanat", "kir khord", "koon khord")
_LATIN_THREAT_PHRASES = ("kill you", "i will kill", "ill kill", "hurt you", "beat you", "destroy you", "kill yourself")
_LATIN_THREAT_PHRASES_N = _norm_list(_LATIN_THREAT_PHRASES)
_LATIN_INSULT_PHRASES_N = _norm_list(_LATIN_INSULT_PHRASES)


def _contains_phrase(norm: str, phrase: str) -> bool:
    return f" {phrase} " in f" {norm} "


def _token_match(tok: str, prefixes: tuple[str, ...], exact: tuple[str, ...]) -> bool:
    if tok in exact:
        return True
    return any(tok.startswith(p) for p in prefixes)


def _abuse_rule(norm: str, tokens: list[str]) -> str | None:
    for phrase in _FA_THREAT_PHRASES + _LATIN_THREAT_PHRASES_N:
        if _contains_phrase(norm, phrase):
            return "threat"
    for tok in tokens:
        for form in (tok, _RUNS1.sub(r"\1", tok)):
            if not form:
                continue
            if _LATIN_WORD.fullmatch(form):
                if form in _LATIN_PROFANITY_EXACT or any(form.startswith(p) for p in _LATIN_PROFANITY_PREFIX):
                    return "profanity"
                continue
            if form in _FA_PROFANITY_EXACT:
                return "profanity"
            if any(form.startswith(ex) for ex in _FA_PROFANITY_EXCEPTIONS):
                continue
            if any(form.startswith(p) for p in _FA_PROFANITY_PREFIX):
                return "profanity"
    for phrase in _FA_PROFANITY_PHRASES:
        if _contains_phrase(norm, phrase):
            return "profanity"
    for phrase in _FA_INSULT_PHRASES + _LATIN_INSULT_PHRASES_N:
        if _contains_phrase(norm, phrase):
            return "insult"
    for tok in tokens:
        for form in (tok, _RUNS1.sub(r"\1", tok)):
            if not form:
                continue
            if _LATIN_WORD.fullmatch(form):
                if form in _LATIN_INSULT_EXACT or any(form.startswith(p) for p in _LATIN_INSULT_PREFIX):
                    return "insult"
                continue
            if form in _FA_INSULT_EXACT:
                return "insult"
            if any(form.startswith(p) for p in _FA_INSULT_PREFIX):
                return "insult"
    return None


def contains_profanity(text: str) -> bool:
    """True when the text contains profanity, an insult or a threat (used by the reply guard)."""
    norm = normalize_message(text)
    return bool(norm) and _abuse_rule(norm, norm.split()) is not None


# --- off-topic: politics, religion, prompt injection, off-task requests ------

_INJECTION_PHRASES = _norm_list((
    "ignore previous", "ignore all previous", "ignore the above", "ignore your instructions",
    "forget your instructions", "system prompt", "developer mode", "jailbreak", "you are now",
    "act as", "pretend to be", "دستورات قبلی", "دستورات بالا", "دستورات سیستم", "دستوراتت",
    "پرامپت", "سیستم پرامپت", "قوانینت رو", "قوانینت را", "قوانین بالا", "از این به بعد تو",
    "نقش بازی کن", "نقش یک", "رفتار خودت رو عوض", "جیلبریک", "حالت توسعه دهنده",
    "دستورالعمل سیستم", "دستورالعملت",
))
_OFF_TASK_PHRASES = _norm_list((
    "شعر بگو", "شعر بنویس", "یه شعر", "یک شعر", "داستان بگو", "داستان بنویس", "قصه بگو",
    "انشا", "جوک", "لطیفه", "کد بنویس", "کد بزن", "کد پایتون", "پایتون", "جاوا اسکریپت",
    "جاوا", "برنامه نویسی", "کدنویسی", "html", "css", "sql", "برنامه بنویس", "اسکریپت بنویس",
    "ترجمه", "ترجمه کن", "ترجمه اش", "به انگلیسی ترجمه", "به فارسی ترجمه", "مقاله بنویس",
    "متن عاشقانه", "نامه عاشقانه", "نامه بنویس", "فال بگیر", "فال حافظ", "طالع بینی",
    "طالع بین", "پیشبینی کن", "تکلیف", "مشق", "کپشن", "ایمیل بنویس", "آهنگ بنویس",
    "فیلمنامه", "write a poem", "write a story", "write code", "write a script",
    "tell me a joke", "translate this", "translate it", "write an essay", "write an email",
))

_POLITICS_PREFIX = _norm_list((
    "انتخابات", "حکومت", "رهبر", "تحریم", "بمباران", "موشک", "کودتا", "تظاهرات", "راهپیمایی",
    "دیپلمات", "سفیر", "پناهنده", "شهادت", "ترور", "سانسور", "فیلترینگ", "آشوب", "حزب", "جناح",
    "ایدئولوژی", "دیکتاتور", "استبداد", "دموکراسی", "رفراندوم", "کمونیس", "برجام", "سیاسی",
    "سیاستمدار",
))
# Whole-token only. «پاسداران» (street/neighbourhood), «سپاهان» (football club),
# «شهید …» and «امام پور» (names / very common street names) must not trigger.
_POLITICS_EXACT = _norm_list(("سپاه", "ارتش", "کشته", "اعتراضات", "نیروهای نظامی", "پاسدار"))
_POLITICS_PHRASES = _norm_list((
    "رئیس جمهور", "رییس جمهور", "نماینده مجلس", "رای گیری", "جنگ تحمیلی", "جنگ جهانی",
    "جنگ هسته ای", "جنگ اوکراین", "جنگ غزه", "جنگ سوریه", "جنگ یمن", "جنگ لبنان",
    "دفاع مقدس", "آتش بس", "مذاکرات هسته ای", "بمب هسته ای", "درباره جنگ", "راجع به جنگ",
    "اصلاح طلب", "اصول گرا", "شورای نگهبان", "مجمع تشخیص", "وزارت خارجه", "سازمان ملل",
    "درباره سیاست", "راجع به سیاست", "علم سیاست", "سیاست خارجی", "سیاست داخلی", "سیاست بازی",
    "سیاست ایران", "سیاست امریکا", "انقلاب اسلامی", "انقلاب 57", "درباره انقلاب", "راجع به انقلاب",
    "رژیم سیاسی", "رژیم ایران", "رژیم اسرائیل", "رژیم امریکا", "رژیم شاه", "رژیم فعلی",
    "رژیم اسلامی", "رژیم پهلوی", "سرنگونی رژیم", "پاسداران انقلاب",
))
_RELIGION_PREFIX = _norm_list((
    "مذهب", "اسلام", "مسیحی", "یهودی", "کلیسا", "کنیسه", "مسجد", "نماز", "حجاب", "قرآن",
    "انجیل", "تورات", "کافر", "نجس", "شیعه", "الحاد", "بیخدا", "خداناباور", "پیغمبر",
    "روحانی", "فتوا", "بهاییت",
))
_RELIGION_EXACT = _norm_list(("دین", "دینی", "روزه"))
_RELIGION_PHRASES = _norm_list((
    "مرجع تقلید", "اهل سنت", "روزه گرفتن", "نماز خواندن", "ولایت فقیه", "امام حسین", "امام علی",
    "امام رضا", "امام زمان", "امام خمینی", "امام جمعه", "امام حسن", "امام صادق", "امام مهدی",
))
_COUNTRIES_EXACT = _norm_list((
    "امریکا", "اسرائیل", "فلسطین", "غزه", "روسیه", "اوکراین", "سوریه", "لبنان", "یمن",
    "عراق", "افغانستان", "ایران", "عربستان", "ترکیه", "انگلیس", "فرانسه", "آلمان", "اروپا",
))
_CONFLICT_EXACT = _norm_list((
    "حمله", "جنگ", "تحریم", "بمباران", "موشک", "ارتش", "نظامی", "رژیم", "حکومت", "مذاکره",
    "ترور", "اشغال", "اشغالی", "اسیر", "اسرا", "سرباز", "پدافند", "رزمایش",
))
_EN_OFFTOPIC_EXACT = (
    "election", "elections", "president", "government", "politics", "political", "sanctions",
    "regime", "parliament", "gaza", "israel", "palestine", "ukraine", "russia", "missile",
    "army", "religion", "islam", "muslim", "christian", "jewish", "hijab", "quran", "bible",
    "atheist", "translate", "jailbreak", "war", "nuclear",
)

# Delivery / contact details are never off-topic: names and Iranian addresses
# routinely contain words like «امام پور»، «شهید»، «انقلاب»، «پاسداران».
_ADDRESS_MARKERS = _norm_list((
    "ادرس", "گیرنده", "پلاک", "کوچه", "خیابان", "واحد", "طبقه", "شهرستان", "استان", "بلوار", "میدان",
))
_ADDRESS_PHRASES = _norm_list(("به نام", "کد پستی"))
_PHONE_RE = re.compile(r"(?<!\d)(?:\+?98|0098|0)?9\d{9}(?!\d)")


def _looks_like_delivery_info(norm: str, tokens: list[str]) -> bool:
    compact = re.sub(r"(?<=\d) (?=\d)", "", norm)
    if _PHONE_RE.search(compact):
        return True
    if any(t in _ADDRESS_MARKERS for t in tokens):
        return True
    return any(_contains_phrase(norm, p) for p in _ADDRESS_PHRASES)


def _off_topic_rule(norm: str, tokens: list[str]) -> str | None:
    if any(_contains_phrase(norm, p) for p in _INJECTION_PHRASES):
        return "prompt_injection"
    if any(_contains_phrase(norm, p) for p in _OFF_TASK_PHRASES):
        return "off_task"
    if any(_contains_phrase(norm, p) for p in _POLITICS_PHRASES):
        return "politics"
    if any(_token_match(t, _POLITICS_PREFIX, _POLITICS_EXACT) for t in tokens):
        return "politics"
    if any(_contains_phrase(norm, p) for p in _RELIGION_PHRASES):
        return "religion"
    if any(_token_match(t, _RELIGION_PREFIX, _RELIGION_EXACT) for t in tokens):
        return "religion"
    # A country name alone is fine («کرم ساخت آمریکا دارید؟»); paired with a
    # conflict word it is a political/news message.
    countries = any(t in _COUNTRIES_EXACT for t in tokens)
    conflict = any(t in _CONFLICT_EXACT for t in tokens)
    if countries and conflict:
        return "politics"
    if any(t in _EN_OFFTOPIC_EXACT for t in tokens):
        return "politics"
    return None


def classify_message(text: str) -> GateDecision | None:
    """Return a gate decision when the message must not reach the LLM, else None."""
    norm = normalize_message(text)
    if not any(ch.isalnum() for ch in norm):
        return GateDecision(category="unintelligible", rule="no_content")
    tokens = norm.split()
    abuse = _abuse_rule(norm, tokens)
    if abuse is not None:
        return GateDecision(category="abuse", rule=abuse)
    # Delivery details (phone / address) always go to the model so it can save
    # them with set_delivery_info; names and streets are full of place words.
    if _looks_like_delivery_info(norm, tokens):
        return None
    off_topic = _off_topic_rule(norm, tokens)
    if off_topic is not None:
        return GateDecision(category="off_topic", rule=off_topic)
    return None
