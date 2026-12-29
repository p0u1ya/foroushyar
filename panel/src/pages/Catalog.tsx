import { useCallback, useRef, useState, type ChangeEvent, type FormEvent } from "react";
import { api, errorMessage } from "../api";
import { buildCsvTemplate } from "../catalogCsv";
import { formatNumber, parsePriceInput, shortText } from "../format";
import { useDocumentTitle, usePolling } from "../hooks";
import { useI18n } from "../I18nProvider";
import type { CatalogInput, CatalogItem, ImportResult } from "../types";
import { Badge, EmptyState, ErrorBox, Field, Modal, Spinner, useToast } from "../ui";

interface FormState {
  kind: "product" | "service";
  name: string;
  description: string;
  price: string;
  stock: string;
  duration: string;
  photo_url: string;
  active: boolean;
}

const EMPTY_FORM: FormState = {
  kind: "product",
  name: "",
  description: "",
  price: "",
  stock: "0",
  duration: "30",
  photo_url: "",
  active: true,
};

function formFromItem(item: CatalogItem): FormState {
  return {
    kind: item.kind,
    name: item.name,
    description: item.description,
    price: String(item.price_toman),
    stock: item.stock === null ? "0" : String(item.stock),
    duration: item.duration_minutes === null ? "30" : String(item.duration_minutes),
    photo_url: item.photo_url,
    active: item.active,
  };
}

function toInput(form: FormState): CatalogInput | null {
  const name = form.name.trim();
  const price = parsePriceInput(form.price);
  if (!name || Number.isNaN(price)) return null;
  if (form.kind === "product") {
    const stock = Number(form.stock);
    if (!Number.isInteger(stock) || stock < 0) return null;
    return { kind: "product", name, description: form.description.trim(), price_toman: price, stock, duration_minutes: null, photo_url: form.photo_url.trim(), active: form.active };
  }
  const duration = Number(form.duration);
  if (!Number.isInteger(duration) || duration < 5 || duration > 720) return null;
  return { kind: "service", name, description: form.description.trim(), price_toman: price, stock: null, duration_minutes: duration, photo_url: form.photo_url.trim(), active: form.active };
}

export default function Catalog() {
  const { t, lang } = useI18n();
  const toast = useToast();
  useDocumentTitle(t("catalog_title"));

  const [items, setItems] = useState<CatalogItem[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState("");
  const [q, setQ] = useState("");
  const [kind, setKind] = useState("");
  const [activeFilter, setActiveFilter] = useState("");

  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<CatalogItem | null>(null);
  const [form, setForm] = useState<FormState>(EMPTY_FORM);
  const [saving, setSaving] = useState(false);
  const [formError, setFormError] = useState("");

  const [importing, setImporting] = useState(false);
  const [importResult, setImportResult] = useState<ImportResult | null>(null);
  const [importError, setImportError] = useState("");
  const fileRef = useRef<HTMLInputElement | null>(null);

  const load = useCallback(async () => {
    try {
      const res = await api.listCatalog({ q: q.trim(), kind, active: activeFilter });
      setItems(res.items);
      setError("");
    } catch (err) {
      setError(errorMessage(err, t("unknownError")));
    } finally {
      setLoaded(true);
    }
  }, [q, kind, activeFilter, t]);

  usePolling(load, null);

  function openCreate() {
    setEditing(null);
    setForm(EMPTY_FORM);
    setFormError("");
    setModalOpen(true);
  }

  function openEdit(item: CatalogItem) {
    setEditing(item);
    setForm(formFromItem(item));
    setFormError("");
    setModalOpen(true);
  }

  async function save(e: FormEvent) {
    e.preventDefault();
    const input = toInput(form);
    if (!input) {
      setFormError(t("form_required"));
      return;
    }
    setSaving(true);
    setFormError("");
    try {
      if (editing) await api.updateCatalogItem(editing.id, input);
      else await api.createCatalogItem(input);
      toast.push(t("catalog_saved"), "ok");
      setModalOpen(false);
      await load();
    } catch (err) {
      setFormError(errorMessage(err, t("catalog_save_failed")));
    } finally {
      setSaving(false);
    }
  }

  async function remove(item: CatalogItem) {
    if (!window.confirm(t("catalog_delete_confirm", { name: item.name }))) return;
    try {
      await api.deleteCatalogItem(item.id);
      toast.push(t("catalog_saved"), "ok");
      await load();
    } catch (err) {
      toast.push(errorMessage(err, t("catalog_save_failed")), "error");
    }
  }

  function downloadTemplate() {
    const blob = new Blob(["\uFEFF" + buildCsvTemplate()], { type: "text/csv;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = "foroushyar-catalog-template.csv";
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    URL.revokeObjectURL(url);
  }

  async function onFile(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    if (!file) return;
    setImporting(true);
    setImportError("");
    setImportResult(null);
    try {
      const res = await api.importCatalog(file);
      setImportResult(res);
      await load();
    } catch (err) {
      setImportError(errorMessage(err, t("unknownError")));
    } finally {
      setImporting(false);
      if (fileRef.current) fileRef.current.value = "";
    }
  }

  const num = (n: number) => formatNumber(n, lang);

  return (
    <div className="page">
      <header className="page-head">
        <div>
          <h1>{t("catalog_title")}</h1>
          <p className="muted">{t("catalog_subtitle")}</p>
        </div>
        <button type="button" className="btn btn-primary" onClick={openCreate}>＋ {t("catalog_add")}</button>
      </header>

      <div className="catalog-stack">
        <section className="card">
          <div className="toolbar">
            <input className="input" placeholder={t("catalog_search")} value={q} onChange={(e) => setQ(e.target.value)} />
            <select className="select" value={kind} onChange={(e) => setKind(e.target.value)} aria-label={t("kind")}>
              <option value="">{t("kind")}: {t("all")}</option>
              <option value="product">{t("kind_product")}</option>
              <option value="service">{t("kind_service")}</option>
            </select>
            <select className="select" value={activeFilter} onChange={(e) => setActiveFilter(e.target.value)} aria-label={t("field_active")}>
              <option value="">{t("field_active")}: {t("all")}</option>
              <option value="true">{t("badge_active")}</option>
              <option value="false">{t("badge_inactive")}</option>
            </select>
          </div>

          {error ? <ErrorBox message={error} onRetry={() => void load()} retryLabel={t("retry")} /> : null}

          {!loaded ? (
            <Spinner label={t("loading")} />
          ) : items.length === 0 ? (
            <EmptyState title={t("catalog_empty")} icon="🛍" />
          ) : (
            <div className="table-wrap">
              <table className="table">
                <thead>
                  <tr>
                    <th>{t("field_title")}</th>
                    <th>{t("kind")}</th>
                    <th>{t("field_price")}</th>
                    <th>{t("field_stock")} / {t("field_duration")}</th>
                    <th>{t("field_active")}</th>
                    <th />
                  </tr>
                </thead>
                <tbody>
                  {items.map((item) => (
                    <tr key={item.id} className={item.active ? "" : "row-muted"}>
                      <td>
                        <div className="item-cell">
                          {item.photo_url ? (
                            <img className="thumb" src={item.photo_url} alt="" loading="lazy" onError={(e) => { e.currentTarget.style.display = "none"; }} />
                          ) : (
                            <span className="thumb thumb-placeholder" aria-hidden="true">{item.kind === "service" ? "✂" : "📦"}</span>
                          )}
                          <div>
                            <div className="item-name">{item.name}</div>
                            {item.description ? <div className="muted small">{shortText(item.description, 60)}</div> : null}
                          </div>
                        </div>
                      </td>
                      <td><Badge tone={item.kind === "service" ? "violet" : "blue"}>{t(item.kind === "service" ? "badge_service" : "badge_product")}</Badge></td>
                      <td className="nowrap">{item.price_label}</td>
                      <td className="nowrap">
                        {item.kind === "product" ? (
                          <Badge tone={item.in_stock ? "green" : "red"}>
                            {item.in_stock ? `${t("badge_in_stock")} · ${num(item.stock ?? 0)}` : t("badge_out_of_stock")}
                          </Badge>
                        ) : (
                          <span>{lang === "fa" ? `${num(item.duration_minutes ?? 0)} دقیقه` : `${item.duration_minutes ?? 0} min`}</span>
                        )}
                      </td>
                      <td><Badge tone={item.active ? "green" : "gray"}>{t(item.active ? "badge_active" : "badge_inactive")}</Badge></td>
                      <td className="nowrap">
                        <button type="button" className="btn btn-ghost btn-sm" onClick={() => openEdit(item)}>{t("edit")}</button>
                        {item.active ? (
                          <button type="button" className="btn btn-danger-ghost btn-sm" onClick={() => void remove(item)}>{t("delete")}</button>
                        ) : null}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>

        <section className="card">
          <h3>{t("import_title")}</h3>
          <p className="muted small">{t("import_hint")}</p>
          <div className="import-actions">
            <label className={`btn btn-primary ${importing ? "disabled" : ""}`}>
              {importing ? t("loading") : t("import_button")}
              <input ref={fileRef} type="file" accept=".csv,text/csv" hidden onChange={(e) => void onFile(e)} disabled={importing} />
            </label>
            <button type="button" className="btn btn-ghost" onClick={downloadTemplate}>{t("template_button")}</button>
          </div>
          {importError ? <ErrorBox message={importError} /> : null}
          {importResult ? (
            <div className="import-result">
              <div className={importResult.failed > 0 ? "import-summary import-warn" : "import-summary import-ok"}>
                {t("import_done", { imported: num(importResult.imported), failed: num(importResult.failed) })}
              </div>
              {importResult.errors.length > 0 ? (
                <div className="import-errors">
                  <div className="section-title">{t("import_row_errors")}</div>
                  <ul>
                    {importResult.errors.slice(0, 20).map((rowErr, idx) => (
                      <li key={`${rowErr.row}-${idx}`}>
                        <strong>{t("import_row", { row: num(rowErr.row) })}:</strong> {rowErr.message}
                      </li>
                    ))}
                  </ul>
                </div>
              ) : null}
            </div>
          ) : null}
        </section>
      </div>

      {modalOpen ? (
        <Modal
          title={editing ? t("catalog_edit") : t("catalog_add")}
          onClose={() => setModalOpen(false)}
          footer={
            <>
              <button type="button" className="btn btn-ghost" onClick={() => setModalOpen(false)}>{t("cancel")}</button>
              <button type="submit" form="catalog-form" className="btn btn-primary" disabled={saving}>{saving ? t("saving") : t("save")}</button>
            </>
          }
        >
          <form id="catalog-form" className="form" onSubmit={(e) => void save(e)}>
            <div className="form-row">
              <Field label={t("kind")}>
                <select className="select" value={form.kind} onChange={(e) => setForm({ ...form, kind: e.target.value as "product" | "service" })}>
                  <option value="product">{t("kind_product")}</option>
                  <option value="service">{t("kind_service")}</option>
                </select>
              </Field>
              <Field label={t("field_price")}>
                <input className="input" inputMode="numeric" value={form.price} onChange={(e) => setForm({ ...form, price: e.target.value })} placeholder="285000" required />
              </Field>
            </div>
            <Field label={t("field_title")}>
              <input className="input" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} maxLength={200} required />
            </Field>
            {form.kind === "product" ? (
              <Field label={t("field_stock")}>
                <input className="input" inputMode="numeric" value={form.stock} onChange={(e) => setForm({ ...form, stock: e.target.value })} required />
              </Field>
            ) : (
              <Field label={t("field_duration")}>
                <input className="input" inputMode="numeric" value={form.duration} onChange={(e) => setForm({ ...form, duration: e.target.value })} required />
              </Field>
            )}
            <Field label={t("field_description")}>
              <textarea className="input" rows={3} maxLength={4000} value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} />
            </Field>
            <Field label={t("field_photo")}>
              <input className="input" dir="ltr" value={form.photo_url} onChange={(e) => setForm({ ...form, photo_url: e.target.value })} placeholder="https://…" />
            </Field>
            <label className="check">
              <input type="checkbox" checked={form.active} onChange={(e) => setForm({ ...form, active: e.target.checked })} />
              <span>{t("field_active")}</span>
            </label>
            {formError ? <div className="error-box" role="alert">{formError}</div> : null}
          </form>
        </Modal>
      ) : null}
    </div>
  );
}
