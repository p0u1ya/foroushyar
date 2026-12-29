// CSV helpers for bulk catalog import. Kept pure for unit tests.

export const CSV_COLUMNS = ["kind", "name", "price_toman", "description", "stock", "duration_minutes", "photo_url", "active"] as const;

function csvCell(value: string | number): string {
  const text = String(value);
  if (/[",\n]/.test(text)) return `"${text.replace(/"/g, '""')}"`;
  return text;
}

export function buildCsvTemplate(): string {
  const rows: (string | number)[][] = [
    [...CSV_COLUMNS],
    ["product", "کرم آبرسان صورت", 285000, "کرم آبرسان و مرطوب‌کننده مناسب پوست خشک", 12, "", "https://example.com/cream.jpg", "true"],
    ["service", "پاکسازی صورت", 450000, "پاکسازی تخصصی پوست صورت", "", 45, "", "true"],
  ];
  return rows.map((row) => row.map(csvCell).join(",")).join("\r\n") + "\r\n";
}
