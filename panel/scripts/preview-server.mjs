#!/usr/bin/env node
// UI preview server: serves the built panel (dist/) with an in-memory mock of
// the Go owner API and auto-login, so the interface can be developed and
// visually reviewed without Postgres/Redis. NOT part of the production stack.
//
//   npm run build && npm run preview:mock   ->  http://127.0.0.1:4173
import { createServer } from "node:http";
import { readFile, stat } from "node:fs/promises";
import { extname, join, normalize } from "node:path";
import { fileURLToPath } from "node:url";

const DIST = fileURLToPath(new URL("../dist", import.meta.url));
const PORT = Number(process.env.PORT || 4173);
const MIME = {
  ".html": "text/html; charset=utf-8",
  ".js": "text/javascript; charset=utf-8",
  ".css": "text/css; charset=utf-8",
  ".svg": "image/svg+xml",
  ".png": "image/png",
  ".woff": "font/woff",
  ".woff2": "font/woff2",
  ".json": "application/json",
};

const now = Date.now();
const ago = (minutes) => new Date(now - minutes * 60000).toISOString();
const fa = (n) => String(n).replace(/\d/g, (d) => "۰۱۲۳۴۵۶۷۸۹"[Number(d)]);
const money = (n) => `${fa(n.toLocaleString("en-US").replace(/,/g, "٬"))} تومان`;

const business = { id: "biz-1", name: "فروشیار دمو", slug: "foroushyar-demo" };
const owner = { id: "u-1", name: "مریم رضایی", email: "demo@foroushyar.ir", role: "owner" };

const catalog = [
  { id: "p1", kind: "product", name: "کرم آبرسان صورت", description: "کرم آبرسان و مرطوب‌کننده مناسب پوست خشک و حساس", price_toman: 285000, stock: 12, duration_minutes: null, photo_url: "", active: true },
  { id: "p2", kind: "product", name: "سرم ویتامین سی", description: "سرم روشن‌کننده و ضدلک با ویتامین سی ۱۰٪", price_toman: 320000, stock: 5, duration_minutes: null, photo_url: "", active: true },
  { id: "p3", kind: "product", name: "رژ لب مات", description: "رژ لب مات و ماندگار با بسته‌بندی مخملی", price_toman: 195000, stock: 0, duration_minutes: null, photo_url: "", active: true },
  { id: "p4", kind: "product", name: "شامپو تقویت‌کننده مو", description: "شامپو بدون سولفات برای تقویت موهای ریزش‌دار", price_toman: 240000, stock: 18, duration_minutes: null, photo_url: "", active: true },
  { id: "p5", kind: "product", name: "ماسک صورت گل‌رز", description: "ماسک آبرسان با عصاره گل رز طبیعی", price_toman: 150000, stock: 7, duration_minutes: null, photo_url: "", active: true },
  { id: "p6", kind: "product", name: "عطر گل رز", description: "ادوپرفیوم زنانه با رایحه گل رز و مشک", price_toman: 480000, stock: 3, duration_minutes: null, photo_url: "", active: true },
  { id: "s1", kind: "service", name: "پاکسازی صورت", description: "پاکسازی تخصصی پوست صورت با بخور و ماساژ", price_toman: 450000, stock: null, duration_minutes: 45, photo_url: "", active: true },
  { id: "s2", kind: "service", name: "مشاوره پوست", description: "مشاوره حضوری با متخصص پوست و مو", price_toman: 150000, stock: null, duration_minutes: 20, photo_url: "", active: true },
  { id: "s3", kind: "service", name: "کاشت ناخن", description: "کاشت ناخن با مواد باکیفیت و طراحی دلخواه", price_toman: 600000, stock: null, duration_minutes: 60, photo_url: "", active: true },
  { id: "s4", kind: "service", name: "لیفت ابرو", description: "لیفت و طراحی ابرو با نخ و رنگ", price_toman: 350000, stock: null, duration_minutes: 30, photo_url: "", active: false },
].map((it, i) => ({
  ...it,
  price_label: money(it.price_toman),
  in_stock: it.stock === null || it.stock > 0,
  created_at: ago(6000 - i * 60),
  updated_at: ago(3000 - i * 30),
}));

const emptyCart = { items: [], item_count: 0, subtotal_toman: 0, subtotal_label: money(0), discount_percent: 0, discount_toman: 0, discount_label: money(0), total_toman: 0, total_label: money(0), approved_discount: false };

const conversations = [
  {
    id: "c1", status: "bot", stage: "negotiating", summary: "", last_message_at: ago(4), created_at: ago(40),
    contact: { id: "ct1", name: "سارا محمدی", username: "", external_id: "web_sess_9f3a2b7c" },
    channel: { id: "ch-web", type: "web", name: "چت وب‌سایت" },
    last_message: "اگر ۱۵ درصد تخفیف بدید همین الان سفارش میدم", last_sender: "customer", pending_discounts: 1,
  },
  {
    id: "c2", status: "human", stage: "negotiating",
    summary: "مشتری درباره زمان ارسال به شهرستان سؤال دارد و خواسته با کارشناس صحبت کند. محصولات بررسی‌شده: کرم آبرسان صورت (۱ عدد). اقدام بعدی: اعلام هزینه و زمان ارسال شهرستان و نهایی‌کردن سفارش.",
    last_message_at: ago(18), created_at: ago(120),
    contact: { id: "ct2", name: "علی کریمی", username: "ali_k72", external_id: "482910374" },
    channel: { id: "ch-tg", type: "telegram", name: "ربات تلگرام @foroushyar_demo_bot" },
    last_message: "سلام، اگر الان سفارش بدم کی به دستم میرسه؟", last_sender: "customer", pending_discounts: 0,
  },
  {
    id: "c3", status: "bot", stage: "paid", summary: "", last_message_at: ago(65), created_at: ago(200),
    contact: { id: "ct3", name: "نگار احمدی", username: "negar_ahmadi", external_id: "551028391" },
    channel: { id: "ch-tg", type: "telegram", name: "ربات تلگرام @foroushyar_demo_bot" },
    last_message: "پرداخت شما با موفقیت انجام شد ✅", last_sender: "agent", pending_discounts: 0,
  },
  {
    id: "c4", status: "bot", stage: "order_placed", summary: "", last_message_at: ago(130), created_at: ago(300),
    contact: { id: "ct4", name: "مینا صادقی", username: "", external_id: "web_sess_4c81de20" },
    channel: { id: "ch-web", type: "web", name: "چت وب‌سایت" },
    last_message: "نوبت شما برای پاکسازی صورت در چهارشنبه ۹ دی ۱۴۰۵ ساعت ۱۰:۰۰ ثبت شد. ✅", last_sender: "agent", pending_discounts: 0,
  },
  {
    id: "c5", status: "bot", stage: "new", summary: "", last_message_at: ago(240), created_at: ago(240),
    contact: { id: "ct5", name: "زهرا موسوی", username: "", external_id: "web_sess_1a77c9f4" },
    channel: { id: "ch-web", type: "web", name: "چت وب‌سایت" },
    last_message: "سلام! 👋 خوش آمدید. چطور می‌توانم کمکتان کنم؟", last_sender: "agent", pending_discounts: 0,
  },
  {
    id: "c6", status: "closed", stage: "lost", summary: "", last_message_at: ago(1500), created_at: ago(1600),
    contact: { id: "ct6", name: "رضا حسینی", username: "reza_h", external_id: "640192837" },
    channel: { id: "ch-tg", type: "telegram", name: "ربات تلگرام @foroushyar_demo_bot" },
    last_message: "متأسفانه این محصول فعلاً در کاتالوگ ما نیست.", last_sender: "agent", pending_discounts: 0,
  },
];

const msg = (id, seq, direction, sender, content, minutesAgo, extra = {}) => ({
  id, seq, direction, sender, content, kind: "text", delivery_status: direction === "outbound" ? "sent" : "received",
  meta: {}, created_at: ago(minutesAgo), ...extra,
});

const threads = {
  c1: [
    msg("m1", 1, "inbound", "customer", "سلام قیمت کرم آبرسان صورت چنده؟", 39),
    msg("m2", 2, "outbound", "agent", "نتیجه بررسی «کرم آبرسان صورت»:\nکرم آبرسان صورت: ۲۸۵٬۰۰۰ تومان — ۱۲ عدد موجود است.", 38),
    msg("m3", 3, "inbound", "customer", "۲ تا میخوام", 30),
    msg("m4", 4, "outbound", "agent", "«کرم آبرسان صورت» × ۲ به سبد خرید اضافه شد. جمع سبد: ۵۷۰٬۰۰۰ تومان. برای ثبت سفارش بفرمایید.", 29),
    msg("m5", 5, "inbound", "customer", "اگر ۱۵ درصد تخفیف بدید همین الان سفارش میدم", 4),
  ],
  c2: [
    msg("m6", 1, "inbound", "customer", "سلام، اگر الان سفارش بدم کی به دستم میرسه؟", 60),
    msg("m7", 2, "outbound", "agent", "برای پاسخ دقیق به این مورد، گفتگو را به همکارم سپردم تا بررسی کند و به‌زودی پاسخ دهد.", 59),
    msg("m8", 3, "outbound", "human", "سلام علی جان، وقت بخیر 🌹 بله سفارش شما امروز ارسال میشه؛ به شهرستان ۳ تا ۵ روز کاری زمان میبره.", 20),
    msg("m9", 4, "inbound", "customer", "سلام، اگر الان سفارش بدم کی به دستم میرسه؟", 18),
  ],
  c3: [
    msg("m10", 1, "inbound", "customer", "سلام قیمت سرم ویتامین سی چنده؟", 190),
    msg("m11", 2, "outbound", "agent", "سرم ویتامین سی: ۳۲۰٬۰۰۰ تومان — ۵ عدد موجود است.", 189),
    msg("m12", 3, "inbound", "customer", "۲ تا میخوام، سفارش رو نهایی کن", 150),
    msg("m13", 4, "outbound", "agent", "سفارش شما ثبت شد ✅\nمبلغ قابل پرداخت: ۶۴۰٬۰۰۰ تومان\nبرای تکمیل پرداخت روی لینک زیر بزنید:\nhttp://localhost:8080/pay/pay_demo_1?token=demo", 149),
    msg("m14", 5, "outbound", "agent", "پرداخت شما با موفقیت انجام شد ✅ سفارش آماده ارسال است.", 65),
  ],
  c4: [
    msg("m15", 1, "inbound", "customer", "برای پاکسازی صورت فردا نوبت خالی دارید؟", 300),
    msg("m16", 2, "outbound", "agent", "برای چهارشنبه ۹ دی ۱۴۰۵: زمان‌های خالی ۱۰:۰۰ و ۱۱:۰۰ و ۱۲:۰۰. کدام را رزرو کنم؟", 299),
    msg("m17", 3, "inbound", "customer", "۱۰:۰۰ خوبه", 131),
    msg("m18", 4, "outbound", "agent", "نوبت شما برای پاکسازی صورت در چهارشنبه ۹ دی ۱۴۰۵ ساعت ۱۰:۰۰ ثبت شد. ✅ هزینه: ۴۵۰٬۰۰۰ تومان که در محل پرداخت می‌شود.", 130),
  ],
  c5: [
    msg("m19", 1, "inbound", "customer", "سلام", 240),
    msg("m20", 2, "outbound", "agent", "سلام! 👋 خوش آمدید. چطور می‌توانم کمکتان کنم؟ می‌توانم درباره محصولات، قیمت‌ها، موجودی، ثبت سفارش یا رزرو نوبت راهنمایی‌تان کنم.", 240),
  ],
  c6: [
    msg("m21", 1, "inbound", "customer", "عطر گل رز موجود دارید؟", 1520),
    msg("m22", 2, "outbound", "agent", "متأسفانه این محصول فعلاً در کاتالوگ ما نیست.", 1500),
  ],
};

const discounts = [
  { id: "d1", conversation_id: "c1", contact_name: "سارا محمدی", requested_percent: 15, reason: "مشتری برای خرید ۲ عدد کرم آبرسان تخفیف ۱۵٪ خواسته است.", status: "pending", customer_safe_message: "این مورد نیاز به تأیید مدیر فروشگاه دارد. نتیجه را به شما اطلاع می‌دهم.", created_at: ago(4), decided_at: null },
  { id: "d2", conversation_id: "c3", contact_name: "نگار احمدی", requested_percent: 10, reason: "درخواست مشتری در سقف مجاز.", status: "approved", customer_safe_message: "تخفیف ۱۰٪ برای شما در نظر گرفته شد.", created_at: ago(155), decided_at: ago(155), decided_by_name: "سیستم (در سقف مجاز)" },
];

const runs = [
  { id: "r1", conversation_id: "c1", contact_name: "سارا محمدی", status: "completed", provider: "mock", model: "foroushyar-rules-v1", error: "", attempts: 1, started_at: ago(4), finished_at: ago(4), reply_message_id: null, inbound_preview: "اگر ۱۵ درصد تخفیف بدید همین الان سفارش میدم" },
  { id: "r2", conversation_id: "c2", contact_name: "علی کریمی", status: "completed", provider: "openai", model: "gpt-4o-mini", error: "", attempts: 1, started_at: ago(59), finished_at: ago(59), reply_message_id: null, inbound_preview: "سلام، اگر الان سفارش بدم کی به دستم میرسه؟" },
  { id: "r3", conversation_id: "c4", contact_name: "مینا صادقی", status: "completed", provider: "mock", model: "foroushyar-rules-v1", error: "", attempts: 1, started_at: ago(130), finished_at: ago(130), reply_message_id: null, inbound_preview: "۱۰:۰۰ خوبه" },
  { id: "r4", conversation_id: "c6", contact_name: "رضا حسینی", status: "failed", provider: "openai", model: "gpt-4o-mini", error: "llm returned HTTP 503: upstream overloaded", attempts: 3, started_at: ago(1500), finished_at: ago(1490), reply_message_id: null, inbound_preview: "عطر گل رز موجود دارید؟" },
];


const orders = [
  {
    id: "ord_a1b2c3d4-1111-4000-8000-000000000001", status: "pending_payment", conversation_id: "c1", contact_name: "سارا محمدی",
    subtotal_toman: 570000, discount_percent: 0, discount_toman: 0, total_toman: 570000, total_label: money(570000),
    recipient_name: "سارا محمدی", recipient_phone: "09123456789", shipping_city: "تهران", shipping_address: "خیابان ولیعصر، پلاک ۱۰، واحد ۲",
    items: [{ name: "کرم آبرسان صورت", quantity: 2, unit_price_toman: 285000, line_total_toman: 570000, line_total_label: money(570000) }],
    flagged_for_review: false, review_reason: "", created_at: ago(3), paid_at: null, expires_at: ago(-25), cancelled_at: null, fulfilled_at: null,
  },
  {
    id: "ord_b2c3d4e5-2222-4000-8000-000000000002", status: "paid", conversation_id: "c3", contact_name: "نگار احمدی",
    subtotal_toman: 640000, discount_percent: 10, discount_toman: 64000, total_toman: 576000, total_label: money(576000),
    recipient_name: "نگار احمدی", recipient_phone: "09351234567", shipping_city: "تهران", shipping_address: "میدان ونک، خیابان گاندی، پلاک ۵",
    items: [{ name: "سرم ویتامین سی", quantity: 2, unit_price_toman: 320000, line_total_toman: 640000, line_total_label: money(640000) }],
    flagged_for_review: false, review_reason: "", created_at: ago(160), paid_at: ago(155), expires_at: null, cancelled_at: null, fulfilled_at: null,
  },
  {
    id: "ord_c3d4e5f6-3333-4000-8000-000000000003", status: "fulfilled", conversation_id: "c4", contact_name: "مینا صادقی",
    subtotal_toman: 150000, discount_percent: 0, discount_toman: 0, total_toman: 150000, total_label: money(150000),
    recipient_name: "مینا صادقی", recipient_phone: "09121112233", shipping_city: "کرج", shipping_address: "میدان طالقانی، کوچه بهار، پلاک ۳",
    items: [{ name: "ماسک صورت گل‌رز", quantity: 1, unit_price_toman: 150000, line_total_toman: 150000, line_total_label: money(150000) }],
    flagged_for_review: false, review_reason: "", created_at: ago(420), paid_at: ago(410), expires_at: null, cancelled_at: null, fulfilled_at: ago(300),
  },
  {
    id: "ord_d4e5f6a7-4444-4000-8000-000000000004", status: "cancelled", conversation_id: "c5", contact_name: "زهرا موسوی",
    subtotal_toman: 240000, discount_percent: 0, discount_toman: 0, total_toman: 240000, total_label: money(240000),
    recipient_name: "زهرا موسوی", recipient_phone: "09901234567", shipping_city: "تهران", shipping_address: "شهرک غرب، بلوار خوردین، پلاک ۱۲",
    items: [{ name: "شامپو تقویت‌کننده مو", quantity: 1, unit_price_toman: 240000, line_total_toman: 240000, line_total_label: money(240000) }],
    flagged_for_review: false, review_reason: "", created_at: ago(95), paid_at: null, expires_at: ago(60), cancelled_at: ago(58), fulfilled_at: null,
  },
  {
    id: "ord_e5f6a7b8-5555-4000-8000-000000000005", status: "cancelled", conversation_id: "c2", contact_name: "علی کریمی",
    subtotal_toman: 480000, discount_percent: 0, discount_toman: 0, total_toman: 480000, total_label: money(480000),
    recipient_name: "علی کریمی", recipient_phone: "09123334455", shipping_city: "تهران", shipping_address: "خیابان آزادی، پلاک ۲۲۰",
    items: [{ name: "عطر گل رز", quantity: 1, unit_price_toman: 480000, line_total_toman: 480000, line_total_label: money(480000) }],
    flagged_for_review: true, review_reason: "paid_after_expiry_out_of_stock", created_at: ago(210), paid_at: ago(120), expires_at: ago(170), cancelled_at: ago(168), fulfilled_at: null,
  },
];


function tehranISODate(offsetDays = 0) {
  const d = new Date(Date.now() + offsetDays * 86400000);
  return new Intl.DateTimeFormat("en-CA", { timeZone: "Asia/Tehran", year: "numeric", month: "2-digit", day: "2-digit" }).format(d);
}
function addDaysISO(iso, n) {
  const d = new Date(`${iso}T12:00:00+03:30`);
  d.setUTCDate(d.getUTCDate() + n);
  return new Intl.DateTimeFormat("en-CA", { timeZone: "Asia/Tehran", year: "numeric", month: "2-digit", day: "2-digit" }).format(d);
}
function tehranWeekStart() {
  const today = tehranISODate(0);
  const wd = new Intl.DateTimeFormat("en-US", { timeZone: "Asia/Tehran", weekday: "short" }).format(new Date(`${today}T12:00:00+03:30`));
  const idx = { Sat: 0, Sun: 1, Mon: 2, Tue: 3, Wed: 4, Thu: 5, Fri: 6 }[wd] ?? 0;
  return addDaysISO(today, -idx);
}
function jalaliDateTime(isoDate, time) {
  const d = new Date(`${isoDate}T12:00:00+03:30`);
  const wd = new Intl.DateTimeFormat("fa-IR", { timeZone: "Asia/Tehran", weekday: "long" }).format(d);
  const dm = new Intl.DateTimeFormat("fa-IR-u-ca-persian", { timeZone: "Asia/Tehran", day: "numeric", month: "long" }).format(d);
  const yr = new Intl.DateTimeFormat("fa-IR-u-ca-persian", { timeZone: "Asia/Tehran", year: "numeric" }).format(d);
  return `${wd} ${dm} ${yr} ساعت ${time}`;
}
function mkAppt(id, status, dateISO, time, minutes, service, contactName, conversationId, price, extra = {}) {
  const startsAt = new Date(`${dateISO}T${time}:00+03:30`);
  const endsAt = new Date(startsAt.getTime() + minutes * 60000);
  return {
    id, status, service_id: "s1", service_name: service, conversation_id: conversationId, contact_name: contactName,
    starts_at: startsAt.toISOString(), ends_at: endsAt.toISOString(), date_iso: dateISO,
    jalali_label: jalaliDateTime(dateISO, time), time_label: moneyDigits(time), price_toman: price, price_label: money(price),
    reminder_sent_at: null, cancelled_at: null, completed_at: null, cancelled_by: "", created_at: ago(600),
    ...extra,
  };
}
function moneyDigits(hhmm) {
  const fa = "۰۱۲۳۴۵۶۷۸۹";
  return hhmm.replace(/[0-9]/g, (d) => fa[Number(d)]);
}

const weekStart = tehranWeekStart();
const todayISO = tehranISODate(0);
const appointments = [
  mkAppt("ap-1", "booked", addDaysISO(weekStart, 1), "10:00", 45, "پاکسازی صورت", "مینا صادقی", "c4", 450000, { reminder_sent_at: ago(60) }),
  mkAppt("ap-2", "completed", weekStart, "09:30", 30, "لیفت و رنگ ابرو", "نگار احمدی", "c3", 350000, { completed_at: ago(200) }),
  mkAppt("ap-3", "cancelled", addDaysISO(weekStart, 2), "12:00", 45, "پاکسازی صورت", "علی کریمی", "c2", 450000, { cancelled_at: ago(90), cancelled_by: "customer" }),
  mkAppt("ap-4", "booked", todayISO, "16:00", 90, "کاشت ناخن", "زهرا موسوی", "c5", 900000),
  mkAppt("ap-5", "booked", addDaysISO(weekStart, 3), "11:30", 30, "مشاوره پوست", "سارا محمدی", "c1", 150000),
];

const events = [
  { id: 14, conversation_id: "c1", contact_name: "سارا محمدی", run_id: "r1", type: "agent_reply", tool_name: "", payload: { handoff: false, reply: "این مورد نیاز به تأیید مدیر فروشگاه دارد. نتیجه را به شما اطلاع می‌دهم." }, created_at: ago(4) },
  { id: 13, conversation_id: "c1", contact_name: "سارا محمدی", run_id: "r1", type: "decision", tool_name: "", payload: { step: 1, action: "tool_call", detail: "request_discount", data: { arguments: { percent: 15, reason: "اگر ۱۵ درصد تخفیف بدید همین الان سفارش میدم" }, ok: true } }, created_at: ago(4) },
  { id: 12, conversation_id: "c1", contact_name: "سارا محمدی", run_id: "r1", type: "tool_call", tool_name: "request_discount", payload: { ok: true, status: 200, cached: false, data: { status: "pending_approval", approved: false, percent: 15 } }, created_at: ago(4) },
  { id: 11, conversation_id: "c2", contact_name: "علی کریمی", run_id: "r2", type: "decision", tool_name: "", payload: { step: 2, action: "auto_handoff", detail: "tool_failure: get_business_info", data: { ok: true } }, created_at: ago(59) },
  { id: 10, conversation_id: "c2", contact_name: "علی کریمی", run_id: "r2", type: "guard_violation", tool_name: "", payload: { rule: "unverified_delivery_time", detail: "وعده «۲ روز» در سیاست ارسال ثبت‌شده نیست" }, created_at: ago(59) },
  { id: 9, conversation_id: "c2", contact_name: "علی کریمی", run_id: "r2", type: "tool_call", tool_name: "get_business_info", payload: { ok: false, error: { code: "tool_unavailable", message: "سرویس ابزار در دسترس نیست" } }, created_at: ago(59) },
  { id: 8, conversation_id: "c3", contact_name: "نگار احمدی", run_id: "", type: "payment_paid", tool_name: "", payload: { order_id: "ord_1002", amount_toman: 640000 }, created_at: ago(65) },
  { id: 7, conversation_id: "c3", contact_name: "نگار احمدی", run_id: "", type: "payment_link_created", tool_name: "", payload: { payment_id: "pay_demo_1", order_id: "ord_1002", amount_toman: 640000, provider: "test" }, created_at: ago(149) },
  { id: 6, conversation_id: "c4", contact_name: "مینا صادقی", run_id: "r3", type: "appointment_booked", tool_name: "", payload: { appointment_id: "apt_1", service_id: "s1", starts_at: "2026-12-30T10:00:00+03:30" }, created_at: ago(130) },
];

const settings = {
  tone: "friendly", discount_cap_percent: 10,
  reminder_hours_before: 24, reminder_text: "",
  owner_webhook_url: "", owner_telegram_chat_id: "123456789", owner_telegram_linked: true,
  working_hours: { sat: { open: "10:00", close: "20:00" }, sun: { open: "10:00", close: "20:00" }, mon: { open: "10:00", close: "20:00" }, tue: { open: "10:00", close: "20:00" }, wed: { open: "10:00", close: "20:00" }, thu: { open: "10:00", close: "18:00" }, fri: null },
  delivery_policy: "ارسال با پیک در تهران ۱ تا ۲ روز کاری و شهرستان ۳ تا ۵ روز کاری. سفارش‌های بالای ۵۰۰ هزار تومان در تهران ارسال رایگان دارند.",
  canned_replies: [
    { key: "greeting", title: "خوش‌آمدگویی چت وب", text: "سلام! 👋 به فروشگاه ما خوش آمدید. چطور می‌توانم کمکتان کنم؟" },
    { key: "follow_up", title: "پیگیری مشتری سرد", text: "سلام! 👋 اگر هنوز سوالی دارید یا می‌خواهید سفارش یا نوبت شما را نهایی کنیم، همین‌جا در خدمتم." },
  ],
  follow_up_enabled: true, follow_up_delay_hours: 24, follow_up_max_attempts: 2, follow_up_max_per_24h: 1, language: "fa", updated_at: ago(600),
};

const channels = [
  { id: "ch-web", type: "web", name: "چت وب‌سایت", status: "active", public_key: "web_demo_foroushyar", webhook_configured: false, created_at: ago(9000) },
  { id: "ch-tg", type: "telegram", name: "ربات تلگرام @foroushyar_demo_bot", status: "active", public_key: "", bot_username: "foroushyar_demo_bot", webhook_configured: true, webhook_url: "https://shop.example.com/webhooks/telegram/ch-tg", created_at: ago(8000) },
];

const team = [
  { id: "u-1", name: "مریم رضایی", email: "demo@foroushyar.ir", role: "owner", created_at: ago(9000) },
  { id: "u-2", name: "حسین نوری", email: "operator@foroushyar.ir", role: "operator", created_at: ago(4000) },
];

function cartFor(convId) {
  if (convId !== "c1") return { ...emptyCart };
  const line = { item_id: "p1", name: "کرم آبرسان صورت", kind: "product", quantity: 2, unit_price_toman: 285000, unit_price_label: money(285000), line_total_toman: 570000, line_total_label: money(570000), stock: 12, in_stock: true, active: true };
  return { ...emptyCart, items: [line], item_count: 2, subtotal_toman: 570000, subtotal_label: money(570000), total_toman: 570000, total_label: money(570000) };
}

function overview() {
  const byStage = { new: 0, negotiating: 0, order_placed: 0, paid: 0, lost: 0 };
  const byStatus = { bot: 0, human: 0, closed: 0 };
  for (const c of conversations) { byStage[c.stage] += 1; byStatus[c.status] += 1; }
  const total = conversations.length;
  const pct = (p, w) => (w === 0 ? 0 : (p / w) * 100);
  return {
    total_conversations: total, by_stage: byStage, by_status: byStatus,
    conversion_rate: pct(byStage.order_placed + byStage.paid, total),
    paid_rate: pct(byStage.paid, total), handoff_rate: pct(byStatus.human, total),
    orders_total: 3, orders_paid: 2, revenue_toman: 1280000, revenue_label: money(1280000),
    pending_discounts: discounts.filter((d) => d.status === "pending").length, follow_ups_30d: 4,
    sales_by_channel: [
      { channel: "web", conversations: 3, paid_orders: 1, revenue_toman: 640000, revenue_label: money(640000), share_percent: 50 },
      { channel: "telegram", conversations: 3, paid_orders: 1, revenue_toman: 640000, revenue_label: money(640000), share_percent: 50 },
    ],
  };
}

function send(res, status, body) {
  const payload = body === undefined ? "" : JSON.stringify(body);
  res.writeHead(status, { "Content-Type": "application/json; charset=utf-8", "Cache-Control": "no-store" });
  res.end(payload);
}

async function readBody(req) {
  const chunks = [];
  for await (const chunk of req) chunks.push(chunk);
  if (!chunks.length) return {};
  try { return JSON.parse(Buffer.concat(chunks).toString("utf8")); } catch { return {}; }
}

async function handleApi(req, res, url) {
  const path = url.pathname;
  const method = req.method || "GET";

  if (path === "/api/me") return send(res, 200, { user: owner, business, today_jalali: "سه‌شنبه ۸ دی ۱۴۰۵" });
  if (path === "/api/reports/overview") return send(res, 200, overview());
  if (path === "/api/team" && method === "GET") return send(res, 200, { members: team });
  if (path === "/api/team" && method === "POST") {
    const body = await readBody(req);
    const member = { id: `u-${team.length + 1}`, name: body.name, email: body.email, role: body.role, created_at: new Date().toISOString() };
    team.push(member);
    return send(res, 201, member);
  }

  if (path === "/api/catalog" && method === "GET") {
    const q = (url.searchParams.get("q") || "").trim();
    const kind = url.searchParams.get("kind") || "";
    const active = url.searchParams.get("active") || "";
    const items = catalog.filter((it) => (!q || it.name.includes(q) || it.description.includes(q)) && (!kind || it.kind === kind) && (!active || String(it.active) === active));
    return send(res, 200, { items, count: items.length });
  }
  if (path === "/api/catalog" && method === "POST") {
    const body = await readBody(req);
    const item = { ...body, id: `p-${catalog.length + 1}`, price_label: money(body.price_toman), in_stock: body.kind === "service" || (body.stock ?? 0) > 0, created_at: new Date().toISOString(), updated_at: new Date().toISOString() };
    catalog.unshift(item);
    return send(res, 201, item);
  }
  const catMatch = path.match(/^\/api\/catalog\/([^/]+)$/);
  if (catMatch && method === "PUT") {
    const body = await readBody(req);
    const idx = catalog.findIndex((it) => it.id === catMatch[1]);
    if (idx < 0) return send(res, 404, { error: { code: "not_found", message: "مورد یافت نشد" } });
    catalog[idx] = { ...catalog[idx], ...body, price_label: money(body.price_toman), in_stock: body.kind === "service" || (body.stock ?? 0) > 0, updated_at: new Date().toISOString() };
    return send(res, 200, catalog[idx]);
  }
  if (catMatch && method === "DELETE") {
    const idx = catalog.findIndex((it) => it.id === catMatch[1]);
    if (idx >= 0) catalog[idx] = { ...catalog[idx], active: false };
    return send(res, 204, undefined);
  }
  if (path === "/api/catalog/import") return send(res, 200, { imported: 3, failed: 1, errors: [{ row: 4, message: "قیمت خالی است" }] });

  if (path === "/api/settings" && method === "GET") {
    return send(res, 200, { settings, channels, public_base_url: "https://shop.example.com", payment_provider: "test", telegram_webhook_base_configured: true });
  }
  if (path === "/api/settings" && method === "PUT") {
    const body = await readBody(req);
    Object.assign(settings, body, { updated_at: new Date().toISOString() });
    return send(res, 200, settings);
  }
  if (path === "/api/channels/web" && method === "POST") {
    const body = await readBody(req);
    const ch = { id: `ch-${Date.now()}`, type: "web", name: body.name || "چت وب‌سایت", status: "active", public_key: "web_preview_newkey123456", webhook_configured: false, created_at: new Date().toISOString() };
    channels.push(ch);
    return send(res, 201, ch);
  }
  if (path === "/api/channels/telegram" && method === "POST") {
    const body = await readBody(req);
    const ch = { id: `ch-${Date.now()}`, type: "telegram", name: body.name || "ربات تلگرام", status: "active", public_key: "", bot_username: "new_preview_bot", webhook_configured: true, webhook_url: `https://shop.example.com/webhooks/telegram/ch-${Date.now()}`, created_at: new Date().toISOString() };
    channels.push(ch);
    return send(res, 201, ch);
  }
  const hookMatch = path.match(/^\/api\/channels\/telegram\/([^/]+)\/webhook$/);
  if (hookMatch) return send(res, 200, { webhook_configured: true, webhook_url: `https://shop.example.com/webhooks/telegram/${hookMatch[1]}` });
  const chMatch = path.match(/^\/api\/channels\/([^/]+)$/);
  if (chMatch && method === "DELETE") {
    const ch = channels.find((c) => c.id === chMatch[1]);
    if (ch) ch.status = "disabled";
    return send(res, 204, undefined);
  }

  if (path === "/api/conversations") {
    const q = (url.searchParams.get("q") || "").trim();
    const status = url.searchParams.get("status") || "";
    const stage = url.searchParams.get("stage") || "";
    const list = conversations.filter((c) => (!q || c.contact.name.includes(q) || c.summary.includes(q)) && (!status || c.status === status) && (!stage || c.stage === stage));
    return send(res, 200, { conversations: list, count: list.length });
  }
  const convMatch = path.match(/^\/api\/conversations\/([^/]+)$/);
  if (convMatch && method === "GET") {
    const conv = conversations.find((c) => c.id === convMatch[1]);
    if (!conv) return send(res, 404, { error: { code: "not_found", message: "گفتگو یافت نشد" } });
    return send(res, 200, {
      conversation: conv, messages: threads[conv.id] || [],
      discount_requests: discounts.filter((d) => d.conversation_id === conv.id).sort((a, b) => (a.created_at < b.created_at ? 1 : -1)),
      runs: runs.filter((r) => r.conversation_id === conv.id).slice(0, 8),
      cart: cartFor(conv.id),
      orders: orders.filter((o) => o.conversation_id === conv.id),
    });
  }
  if (convMatch && method === "PATCH") {
    const conv = conversations.find((c) => c.id === convMatch[1]);
    const body = await readBody(req);
    if (!conv) return send(res, 404, { error: { code: "not_found", message: "گفتگو یافت نشد" } });
    if (body.stage) conv.stage = body.stage;
    if (body.status) conv.status = body.status;
    return send(res, 200, { id: conv.id, stage: conv.stage, status: conv.status, summary: conv.summary });
  }
  const replyMatch = path.match(/^\/api\/conversations\/([^/]+)\/messages$/);
  if (replyMatch && method === "POST") {
    const conv = conversations.find((c) => c.id === replyMatch[1]);
    const body = await readBody(req);
    if (!conv) return send(res, 404, { error: { code: "not_found", message: "گفتگو یافت نشد" } });
    const list = threads[conv.id] || (threads[conv.id] = []);
    const created = msg(`m-${Date.now()}`, list.length + 1, "outbound", "human", body.text, 0);
    list.push(created);
    conv.status = "human";
    conv.last_message = body.text;
    conv.last_sender = "human";
    conv.last_message_at = created.created_at;
    return send(res, 201, created);
  }
  const readMatch = path.match(/^\/api\/conversations\/([^/]+)\/read$/);
  if (readMatch) return send(res, 200, { ok: true });

  if (path === "/api/appointments" && method === "GET") {
    const from = url.searchParams.get("from") || "";
    const to = url.searchParams.get("to") || "";
    const status = url.searchParams.get("status") || "";
    const list = appointments
      .filter((a) => (!status || a.status === status) && (!from || a.date_iso >= from) && (!to || a.date_iso <= to))
      .sort((a, b) => (a.starts_at < b.starts_at ? -1 : 1));
    return send(res, 200, { appointments: list, count: list.length });
  }
  const apptMatch = path.match(/^\/api\/appointments\/([^/]+)\/(cancel|complete)$/);
  if (apptMatch && method === "POST") {
    const ap = appointments.find((x) => x.id === apptMatch[1]);
    if (!ap) return send(res, 404, { error: { code: "not_found", message: "نوبت یافت نشد" } });
    if (ap.status !== "booked") return send(res, 409, { error: { code: "invalid_state", message: "این نوبت قابل تغییر نیست" } });
    if (apptMatch[2] === "cancel") {
      ap.status = "cancelled";
      ap.cancelled_at = new Date().toISOString();
      ap.cancelled_by = "owner";
    } else {
      ap.status = "completed";
      ap.completed_at = new Date().toISOString();
    }
    return send(res, 200, { ok: true, appointment: ap });
  }
  if (path === "/api/settings/telegram-link" && method === "POST") {
    const tg = channels.find((c) => c.type === "telegram" && c.status === "active");
    if (!tg) return send(res, 409, { error: { code: "no_telegram_channel", message: "ابتدا ربات تلگرام را متصل کنید." } });
    return send(res, 200, {
      code: "fy12ab34cd", bot_username: tg.bot_username,
      deep_link: `https://t.me/${tg.bot_username}?start=fy12ab34cd`,
      expires_note: "کد را در ربات تلگرام فروشگاه ارسال کنید.",
    });
  }
  if (path === "/api/settings/telegram-link" && method === "DELETE") {
    settings.owner_telegram_chat_id = "";
    settings.owner_telegram_linked = false;
    return send(res, 200, { ok: true, telegram_linked: false });
  }
  if (path === "/api/settings/notifications/test" && method === "POST") {
    const sent = [];
    if (settings.owner_telegram_linked) sent.push("telegram");
    if (settings.owner_webhook_url) sent.push("webhook");
    if (sent.length === 0) return send(res, 400, { error: { code: "no_notification_sink", message: "هیچ مقصد اعلانی تنظیم نشده است." } });
    return send(res, 200, { ok: true, sent, failed: {} });
  }

  if (path === "/api/orders" && method === "GET") {
    const status = url.searchParams.get("status") || "";
    const flagged = url.searchParams.get("flagged") === "true";
    const list = orders.filter((o) => (!status || o.status === status) && (!flagged || o.flagged_for_review));
    return send(res, 200, { orders: list, count: list.length });
  }
  const orderMatch = path.match(/^\/api\/orders\/([^/]+)\/(cancel|fulfill)$/);
  if (orderMatch && method === "POST") {
    const o = orders.find((x) => x.id === orderMatch[1]);
    if (!o) return send(res, 404, { error: { code: "not_found", message: "سفارش یافت نشد" } });
    if (orderMatch[2] === "cancel") {
      if (o.status !== "pending_payment") return send(res, 409, { error: { code: "invalid_state", message: "این سفارش قابل لغو نیست" } });
      o.status = "cancelled";
      o.cancelled_at = new Date().toISOString();
      o.expires_at = null;
    } else {
      if (o.status !== "paid") return send(res, 409, { error: { code: "invalid_state", message: "فقط سفارش پرداخت‌شده را می‌توان تحویل‌شده کرد" } });
      o.status = "fulfilled";
      o.fulfilled_at = new Date().toISOString();
    }
    return send(res, 200, { ok: true, order: o });
  }

  if (path === "/api/discount-requests") {
    const status = url.searchParams.get("status") || "";
    const list = discounts.filter((d) => !status || d.status === status);
    return send(res, 200, { requests: list, count: list.length });
  }
  const discMatch = path.match(/^\/api\/discount-requests\/([^/]+)\/(approve|reject)$/);
  if (discMatch && method === "POST") {
    const d = discounts.find((x) => x.id === discMatch[1]);
    if (!d) return send(res, 404, { error: { code: "not_found", message: "درخواست تخفیف یافت نشد" } });
    if (d.status !== "pending") return send(res, 409, { error: { code: "already_decided", message: "این درخواست قبلاً بررسی شده است" } });
    const approve = discMatch[2] === "approve";
    d.status = approve ? "approved" : "rejected";
    d.decided_at = new Date().toISOString();
    d.decided_by_name = owner.name;
    const text = approve ? `مدیر فروشگاه با درخواست شما موافقت کرد: تخفیف ${fa(d.requested_percent)}٪ برای خرید شما فعال شد. 🎉` : "متأسفانه درخواست شما تأیید نشد. می‌توانم سفارش را با قیمت اصلی ثبت کنم.";
    const conv = conversations.find((c) => c.id === d.conversation_id);
    if (conv) {
      conv.pending_discounts = 0;
      const list = threads[conv.id] || (threads[conv.id] = []);
      list.push(msg(`m-${Date.now()}`, list.length + 1, "outbound", "agent", text, 0));
      conv.last_message = text;
      conv.last_sender = "agent";
      conv.last_message_at = new Date().toISOString();
    }
    return send(res, 200, { id: d.id, conversation_id: d.conversation_id, status: d.status, requested_percent: d.requested_percent, message_id: `m-${Date.now()}`, message: text, delivery_warning: "" });
  }

  if (path === "/api/agent-runs") {
    const convId = url.searchParams.get("conversation_id") || "";
    const list = runs.filter((r) => !convId || r.conversation_id === convId);
    return send(res, 200, { runs: list, count: list.length });
  }
  const runMatch = path.match(/^\/api\/agent-runs\/([^/]+)$/);
  if (runMatch) {
    const run = runs.find((r) => r.id === runMatch[1]);
    if (!run) return send(res, 404, { error: { code: "not_found", message: "اجرای عامل یافت نشد" } });
    const runEvents = events.filter((e) => e.run_id === run.id).sort((a, b) => a.id - b.id).map((e, i) => ({ ...e, id: i + 1 }));
    return send(res, 200, { run, events: runEvents });
  }
  if (path === "/api/agent-logs") {
    const convId = url.searchParams.get("conversation_id") || "";
    const type = url.searchParams.get("type") || "";
    const list = events.filter((e) => (!convId || e.conversation_id === convId) && (!type || e.type === type));
    return send(res, 200, { events: list, count: list.length });
  }

  return send(res, 404, { error: { code: "not_found", message: "مسیر پیدا نشد" } });
}

const AUTO_LOGIN = `<script>try{localStorage.setItem("fy_token","preview-token")}catch(e){}</script>`;

const server = createServer(async (req, res) => {
  try {
    const url = new URL(req.url || "/", `http://${req.headers.host || "127.0.0.1"}`);
    if (url.pathname.startsWith("/api/")) return await handleApi(req, res, url);

    let filePath = normalize(join(DIST, decodeURIComponent(url.pathname)));
    if (!filePath.startsWith(DIST)) filePath = join(DIST, "index.html");
    let data;
    try {
      const info = await stat(filePath);
      if (info.isDirectory()) throw new Error("dir");
      data = await readFile(filePath);
    } catch {
      filePath = join(DIST, "index.html");
      data = await readFile(filePath);
    }
    const ext = extname(filePath);
    if (ext === ".html") {
      const html = data.toString("utf8").replace("<head>", `<head>${AUTO_LOGIN}`);
      res.writeHead(200, { "Content-Type": MIME[".html"], "Cache-Control": "no-store" });
      return res.end(html);
    }
    res.writeHead(200, { "Content-Type": MIME[ext] || "application/octet-stream" });
    res.end(data);
  } catch (err) {
    res.writeHead(500, { "Content-Type": "text/plain; charset=utf-8" });
    res.end(`preview server error: ${err?.message || err}`);
  }
});

server.listen(PORT, "127.0.0.1", () => {
  console.log(`ForoushYar panel preview (mock API, auto-login): http://127.0.0.1:${PORT}`);
});
