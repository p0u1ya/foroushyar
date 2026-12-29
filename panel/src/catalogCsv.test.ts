import { describe, expect, it } from "vitest";
import { buildCsvTemplate, CSV_COLUMNS } from "./catalogCsv";
import { isStage, STAGES, stageKey, WEEKDAYS } from "./stages";

describe("buildCsvTemplate", () => {
  it("starts with the exact header the core expects", () => {
    const lines = buildCsvTemplate().split("\r\n");
    expect(lines[0]).toBe(CSV_COLUMNS.join(","));
    expect(lines[0]).toBe("kind,name,price_toman,description,stock,duration_minutes,photo_url,active");
  });

  it("ships one product and one service example", () => {
    const lines = buildCsvTemplate().trim().split("\r\n");
    expect(lines).toHaveLength(3);
    expect(lines[1].startsWith("product,")).toBe(true);
    expect(lines[2].startsWith("service,")).toBe(true);
    expect(lines[1]).toContain(",285000,");
    expect(lines[2]).toContain(",450000,");
  });
});

describe("stages", () => {
  it("has the five pipeline stages in order", () => {
    expect(STAGES).toEqual(["new", "negotiating", "order_placed", "paid", "lost"]);
    expect(isStage("paid")).toBe(true);
    expect(isStage("won")).toBe(false);
  });

  it("maps unknown stages to themselves", () => {
    expect(stageKey("order_placed")).toBe("stage_order_placed");
    expect(stageKey("mystery")).toBe("mystery");
  });

  it("lists the seven weekdays starting on Saturday", () => {
    expect(WEEKDAYS.map((d) => d.key)).toEqual(["sat", "sun", "mon", "tue", "wed", "thu", "fri"]);
  });
});
