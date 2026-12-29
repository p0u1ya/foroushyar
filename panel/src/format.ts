import type { Lang } from "./i18n";

const FA_DIGITS = "۰۱۲۳۴۵۶۷۸۹";

export function toPersianDigits(input: string | number): string {
  return String(input).replace(/\d/g, (d) => FA_DIGITS[Number(d)]);
}

export function formatNumber(value: number, lang: Lang): string {
  try {
    return new Intl.NumberFormat(lang === "fa" ? "fa-IR" : "en-US").format(value);
  } catch {
    return String(value);
  }
}

export function formatToman(toman: number, lang: Lang): string {
  const n = formatNumber(toman, lang);
  return lang === "fa" ? `${n} تومان` : `${n} Toman`;
}

export function formatPercent(value: number, lang: Lang): string {
  const rounded = Math.round(value * 10) / 10;
  const text = Number.isInteger(rounded) ? String(rounded) : rounded.toFixed(1);
  if (lang === "fa") return `${toPersianDigits(text).replace(".", "٫")}٪`;
  return `${text}%`;
}

export function formatDateTime(iso: string | null | undefined, lang: Lang): string {
  if (!iso) return "—";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "—";
  try {
    return new Intl.DateTimeFormat(lang === "fa" ? "fa-IR-u-ca-persian" : "en-GB", {
      dateStyle: "medium",
      timeStyle: "short",
    }).format(date);
  } catch {
    return date.toISOString();
  }
}

/** Short relative time; `now` is injectable for tests. */
export function timeAgo(iso: string | null | undefined, lang: Lang, now: number = Date.now()): string {
  if (!iso) return "—";
  const t = new Date(iso).getTime();
  if (Number.isNaN(t)) return "—";
  const diffSec = Math.max(0, Math.floor((now - t) / 1000));
  const fa = lang === "fa";
  if (diffSec < 60) return fa ? "لحظاتی پیش" : "just now";
  const min = Math.floor(diffSec / 60);
  if (min < 60) return fa ? `${toPersianDigits(min)} دقیقه پیش` : `${min}m ago`;
  const hours = Math.floor(min / 60);
  if (hours < 24) return fa ? `${toPersianDigits(hours)} ساعت پیش` : `${hours}h ago`;
  const days = Math.floor(hours / 24);
  if (days < 30) return fa ? `${toPersianDigits(days)} روز پیش` : `${days}d ago`;
  return formatDateTime(iso, lang);
}

export function shortText(text: string, max: number): string {
  const clean = (text ?? "").replace(/\s+/g, " ").trim();
  if (clean.length <= max) return clean;
  return clean.slice(0, Math.max(0, max - 1)).trimEnd() + "…";
}

/** Parses a price typed with Persian or Latin digits and thousands separators. */
export function parsePriceInput(raw: string): number {
  const normalized = raw
    .replace(/[۰-۹]/g, (d) => String(FA_DIGITS.indexOf(d)))
    .replace(/[٠-٩]/g, (d) => String("٠١٢٣٤٥٦٧٨٩".indexOf(d)))
    .replace(/[,٬،\s]/g, "");
  if (normalized === "" || !/^\d+$/.test(normalized)) return NaN;
  return Number(normalized);
}
