// Pure date helpers for the appointments calendar.
//
// Dates are ISO "YYYY-MM-DD" strings that name a calendar day in Asia/Tehran;
// the Persian week starts on Saturday. Everything here is pure so the week
// grouping can be unit tested without a browser.

import type { Lang } from "./types";

const TEHRAN = "Asia/Tehran";
const WEEKDAY_INDEX: Record<string, number> = { Sat: 0, Sun: 1, Mon: 2, Tue: 3, Wed: 4, Thu: 5, Fri: 6 };

function noonInTehran(iso: string): Date {
  return new Date(`${iso}T12:00:00+03:30`);
}

function isoOf(date: Date): string {
  // en-CA formats a date as YYYY-MM-DD.
  return new Intl.DateTimeFormat("en-CA", { timeZone: TEHRAN, year: "numeric", month: "2-digit", day: "2-digit" }).format(date);
}

/** Today's calendar day in Tehran, independent of the browser's timezone. */
export function tehranTodayISO(now: Date = new Date()): string {
  return isoOf(now);
}

export function addDaysISO(iso: string, days: number): string {
  const date = noonInTehran(iso);
  date.setUTCDate(date.getUTCDate() + days);
  return isoOf(date);
}

/** Saturday of the week that contains `iso`. */
export function startOfWeekISO(iso: string): string {
  const weekday = new Intl.DateTimeFormat("en-US", { timeZone: TEHRAN, weekday: "short" }).format(noonInTehran(iso));
  const offset = WEEKDAY_INDEX[weekday] ?? 0;
  return addDaysISO(iso, -offset);
}

/** The seven days (Saturday..Friday) of the week starting at `startISO`. */
export function weekDates(startISO: string): string[] {
  return Array.from({ length: 7 }, (_, i) => addDaysISO(startISO, i));
}

/** "جمعه ۱۱ دی" in Persian, "Friday Dey 11" in English. */
export function jalaliDayLabel(iso: string, lang: Lang): string {
  const date = noonInTehran(iso);
  const loc = lang === "fa" ? "fa-IR" : "en-US";
  const weekday = new Intl.DateTimeFormat(loc, { timeZone: TEHRAN, weekday: "long" }).format(date);
  const dayMonth = new Intl.DateTimeFormat(`${loc}-u-ca-persian`, { timeZone: TEHRAN, day: "numeric", month: "long" }).format(date);
  return `${weekday} ${dayMonth}`;
}

/** Short numeric day label for a column header, e.g. "۱۱ دی". */
export function jalaliDayShort(iso: string, lang: Lang): string {
  const loc = lang === "fa" ? "fa-IR" : "en-US";
  return new Intl.DateTimeFormat(`${loc}-u-ca-persian`, { timeZone: TEHRAN, day: "numeric", month: "long" }).format(noonInTehran(iso));
}

/** Group items by their `date_iso`, keeping every requested day (even empty ones). */
export function groupByDate<T extends { date_iso: string }>(items: T[], dates: string[]): Record<string, T[]> {
  const out: Record<string, T[]> = {};
  for (const date of dates) out[date] = [];
  for (const item of items) {
    if (!out[item.date_iso]) out[item.date_iso] = [];
    out[item.date_iso].push(item);
  }
  return out;
}
