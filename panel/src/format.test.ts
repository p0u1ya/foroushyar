import { describe, expect, it } from "vitest";
import {
  formatNumber,
  formatPercent,
  formatToman,
  parsePriceInput,
  shortText,
  timeAgo,
  toPersianDigits,
} from "./format";

describe("toPersianDigits", () => {
  it("maps latin digits", () => {
    expect(toPersianDigits("1405-10-08")).toBe("۱۴۰۵-۱۰-۰۸");
    expect(toPersianDigits(42)).toBe("۴۲");
  });
});

describe("formatNumber / formatToman", () => {
  it("formats Persian numbers with Persian digits", () => {
    expect(formatNumber(1234, "fa")).toBe("۱٬۲۳۴");
    expect(formatToman(285000, "fa")).toMatch(/^۲۸۵.۰۰۰ تومان$/);
  });

  it("formats English numbers", () => {
    expect(formatNumber(1234, "en")).toBe("1,234");
    expect(formatToman(1000, "en")).toBe("1,000 Toman");
  });
});

describe("formatPercent", () => {
  it("rounds to one decimal and localizes", () => {
    expect(formatPercent(25, "fa")).toBe("۲۵٪");
    expect(formatPercent(12.34, "fa")).toBe("۱۲٫۳٪");
    expect(formatPercent(25, "en")).toBe("25%");
    expect(formatPercent(33.333, "en")).toBe("33.3%");
  });
});

describe("timeAgo", () => {
  const now = Date.parse("2026-12-29T12:00:00Z");
  const ago = (seconds: number) => new Date(now - seconds * 1000).toISOString();

  it("uses Persian phrases", () => {
    expect(timeAgo(ago(20), "fa", now)).toBe("لحظاتی پیش");
    expect(timeAgo(ago(5 * 60), "fa", now)).toBe("۵ دقیقه پیش");
    expect(timeAgo(ago(3 * 3600), "fa", now)).toBe("۳ ساعت پیش");
    expect(timeAgo(ago(2 * 86400), "fa", now)).toBe("۲ روز پیش");
  });

  it("uses English phrases", () => {
    expect(timeAgo(ago(20), "en", now)).toBe("just now");
    expect(timeAgo(ago(5 * 60), "en", now)).toBe("5m ago");
    expect(timeAgo(ago(3 * 3600), "en", now)).toBe("3h ago");
    expect(timeAgo(ago(2 * 86400), "en", now)).toBe("2d ago");
  });

  it("handles future and invalid timestamps", () => {
    expect(timeAgo(ago(-30), "en", now)).toBe("just now");
    expect(timeAgo("not-a-date", "fa", now)).toBe("—");
    expect(timeAgo(null, "fa", now)).toBe("—");
  });
});

describe("shortText", () => {
  it("collapses whitespace and truncates with an ellipsis", () => {
    expect(shortText("  سلام   دنیا  ", 20)).toBe("سلام دنیا");
    const cut = shortText("کرم آبرسان صورت", 6);
    expect(cut.endsWith("…")).toBe(true);
    expect(cut.length).toBeLessThanOrEqual(6);
  });
});

describe("parsePriceInput", () => {
  it("accepts Persian digits and separators", () => {
    expect(parsePriceInput("۲۸۵,۰۰۰")).toBe(285000);
    expect(parsePriceInput("1٬250٬000")).toBe(1250000);
    expect(parsePriceInput(" 12 000 ")).toBe(12000);
  });

  it("rejects garbage", () => {
    expect(Number.isNaN(parsePriceInput("abc"))).toBe(true);
    expect(Number.isNaN(parsePriceInput(""))).toBe(true);
    expect(Number.isNaN(parsePriceInput("-5"))).toBe(true);
  });
});
