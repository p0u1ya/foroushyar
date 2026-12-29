import { readFileSync, readdirSync, statSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import { dictionaries, missingKeys, translate } from "./i18n";

const SRC_DIR = fileURLToPath(new URL(".", import.meta.url));

describe("dictionaries", () => {
  it("English has every Persian key", () => {
    expect(missingKeys("en")).toEqual([]);
    expect(missingKeys("fa")).toEqual([]);
  });

  it("has no empty strings", () => {
    for (const lang of ["fa", "en"] as const) {
      for (const [key, value] of Object.entries(dictionaries[lang])) {
        expect(value.trim(), `${lang}.${key}`).not.toBe("");
      }
    }
  });
});

describe("translate", () => {
  it("interpolates parameters", () => {
    expect(translate("en", "approve_confirm", { percent: 15 })).toBe("Activate a 15% discount for this customer?");
    expect(translate("fa", "approve_confirm", { percent: "۱۵" })).toContain("۱۵");
  });

  it("keeps unknown placeholders and falls back to the key", () => {
    expect(translate("en", "stat_of")).toBe("of {total}");
    expect(translate("en", "no_such_key")).toBe("no_such_key");
  });

  it("translates nav labels differently per language", () => {
    expect(translate("fa", "nav_inbox")).toBe("صندوق گفتگو");
    expect(translate("en", "nav_inbox")).toBe("Inbox");
  });
});

function collectSourceFiles(dir: string, out: string[] = []): string[] {
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry);
    if (statSync(full).isDirectory()) collectSourceFiles(full, out);
    else if (/\.(tsx?|ts)$/.test(entry) && !entry.endsWith(".test.ts")) out.push(full);
  }
  return out;
}

describe("literal translation keys in the UI", () => {
  it("all exist in the Persian dictionary", () => {
    const root = SRC_DIR;
    const files = collectSourceFiles(root).filter((f) => !f.endsWith("i18n.ts"));
    const missing: string[] = [];
    const pattern = /\bt\("([a-z0-9_]+)"/g;
    for (const file of files) {
      const source = readFileSync(file, "utf8");
      let match: RegExpExecArray | null;
      while ((match = pattern.exec(source)) !== null) {
        if (!(match[1] in dictionaries.fa)) missing.push(`${match[1]} (${file.replace(root, "src")})`);
      }
    }
    expect(missing).toEqual([]);
  });
});
