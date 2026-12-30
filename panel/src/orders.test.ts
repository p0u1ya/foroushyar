import { describe, expect, it } from "vitest";
import { dictionaries, missingKeys } from "./i18n";
import { ORDER_STATUSES, orderStatusKey } from "./stages";

describe("order status labels", () => {
  it("maps every order status to a key present in both dictionaries", () => {
    for (const status of ORDER_STATUSES) {
      const key = orderStatusKey(status);
      expect(key, status).not.toBe(status);
      expect(dictionaries.fa[key], `fa:${key}`).toBeTruthy();
      expect(dictionaries.en[key], `en:${key}`).toBeTruthy();
    }
  });

  it("falls back to the raw value for unknown statuses", () => {
    expect(orderStatusKey("mystery")).toBe("mystery");
  });

  it("has no English key missing that Persian has", () => {
    expect(missingKeys("en")).toEqual([]);
  });
});
