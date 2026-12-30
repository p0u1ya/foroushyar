import { describe, expect, it } from "vitest";
import { addDaysISO, groupByDate, jalaliDayLabel, startOfWeekISO, tehranTodayISO, weekDates } from "./appointments";

describe("Tehran calendar helpers", () => {
  it("computes today in Tehran regardless of the UTC day", () => {
    // 22:00 UTC is already 01:30 the next day in Tehran (UTC+03:30).
    expect(tehranTodayISO(new Date("2026-12-30T22:00:00Z"))).toBe("2026-12-31");
    expect(tehranTodayISO(new Date("2026-12-30T10:00:00Z"))).toBe("2026-12-30");
  });

  it("adds days across month and year boundaries", () => {
    expect(addDaysISO("2026-12-31", 1)).toBe("2027-01-01");
    expect(addDaysISO("2027-01-01", -1)).toBe("2026-12-31");
    expect(addDaysISO("2026-12-26", 6)).toBe("2027-01-01");
  });

  it("starts the Persian week on Saturday", () => {
    // 2027-01-01 is a Friday: its week starts on Saturday 2026-12-26.
    expect(startOfWeekISO("2027-01-01")).toBe("2026-12-26");
    expect(startOfWeekISO("2026-12-26")).toBe("2026-12-26");
    // 2026-12-30 is a Wednesday.
    expect(startOfWeekISO("2026-12-30")).toBe("2026-12-26");
    expect(startOfWeekISO("2026-12-27")).toBe("2026-12-26");
  });

  it("lists seven consecutive days from Saturday to Friday", () => {
    expect(weekDates("2026-12-26")).toEqual([
      "2026-12-26",
      "2026-12-27",
      "2026-12-28",
      "2026-12-29",
      "2026-12-30",
      "2026-12-31",
      "2027-01-01",
    ]);
  });

  it("labels days with the Persian calendar in both languages", () => {
    expect(jalaliDayLabel("2027-01-01", "fa")).toBe("جمعه ۱۱ دی");
    expect(jalaliDayLabel("2027-01-01", "en")).toBe("Friday Dey 11");
    expect(jalaliDayLabel("2026-12-30", "fa")).toBe("چهارشنبه ۹ دی");
  });

  it("groups appointments by day and keeps empty days", () => {
    const dates = weekDates("2026-12-26");
    const grouped = groupByDate(
      [
        { id: "a", date_iso: "2026-12-30" },
        { id: "b", date_iso: "2026-12-30" },
        { id: "c", date_iso: "2027-01-01" },
      ],
      dates,
    );
    expect(grouped["2026-12-30"].map((x) => x.id)).toEqual(["a", "b"]);
    expect(grouped["2027-01-01"].map((x) => x.id)).toEqual(["c"]);
    expect(grouped["2026-12-28"]).toEqual([]);
    expect(Object.keys(grouped)).toHaveLength(7);
  });
});
