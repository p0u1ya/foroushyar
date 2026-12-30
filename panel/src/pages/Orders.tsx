import { useCallback, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { api, errorMessage } from "../api";
import { useAuth } from "../auth";
import { formatDateTime, toPersianDigits } from "../format";
import { useDocumentTitle, usePolling } from "../hooks";
import { useI18n } from "../I18nProvider";
import { orderStatusKey } from "../stages";
import type { Order, OrderStatus } from "../types";
import { Badge, EmptyState, ErrorBox, Modal, Spinner, useToast } from "../ui";

const STATUS_TONE: Record<OrderStatus, "amber" | "green" | "blue" | "gray"> = {
  pending_payment: "amber",
  paid: "green",
  fulfilled: "blue",
  cancelled: "gray",
};

type Filter = "all" | "flagged" | OrderStatus;
const FILTERS: Filter[] = ["all", "pending_payment", "paid", "fulfilled", "cancelled", "flagged"];

function filterLabel(t: (key: string) => string, filter: Filter): string {
  if (filter === "all") return t("orders_filter_all");
  if (filter === "flagged") return t("orders_filter_flagged");
  return t(orderStatusKey(filter));
}

export default function Orders() {
  const { t, lang } = useI18n();
  const toast = useToast();
  const { isOwner } = useAuth();
  useDocumentTitle(t("orders_title"));
  const [params, setParams] = useSearchParams();
  const rawFilter = params.get("filter") ?? "all";
  const filter: Filter = (FILTERS as string[]).includes(rawFilter) ? (rawFilter as Filter) : "all";

  const [orders, setOrders] = useState<Order[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState<string | null>(null);
  const [confirm, setConfirm] = useState<{ order: Order; action: "cancel" | "fulfill" } | null>(null);

  const load = useCallback(async () => {
    try {
      const query = filter === "flagged" ? { flagged: "true" } : filter === "all" ? {} : { status: filter };
      const res = await api.listOrders(query);
      setOrders(res.orders);
      setError("");
    } catch (err) {
      setError(errorMessage(err, t("unknownError")));
    } finally {
      setLoaded(true);
    }
  }, [filter, t]);

  usePolling(load, 15000);

  async function runAction(order: Order, action: "cancel" | "fulfill") {
    setBusy(order.id);
    try {
      if (action === "cancel") {
        await api.cancelOrder(order.id);
        toast.push(t("order_cancelled_toast"), "ok");
      } else {
        await api.fulfillOrder(order.id);
        toast.push(t("order_fulfilled_toast"), "ok");
      }
      setConfirm(null);
      await load();
    } catch (err) {
      toast.push(errorMessage(err, t("unknownError")), "error");
    } finally {
      setBusy(null);
    }
  }

  if (!loaded) return <Spinner label={t("loading")} />;

  return (
    <div className="page">
      <header className="page-head">
        <div>
          <h1>{t("orders_title")}</h1>
          <p className="muted">{t("orders_subtitle")}</p>
        </div>
        <button type="button" className="btn btn-ghost" onClick={() => void load()}>
          ↻ {t("orders_refresh")}
        </button>
      </header>

      {error ? <ErrorBox message={error} onRetry={() => void load()} retryLabel={t("retry")} /> : null}

      <div className="tabs tabs-inline orders-tabs" role="tablist">
        {FILTERS.map((f) => (
          <button
            key={f}
            type="button"
            role="tab"
            aria-selected={filter === f}
            className={`tab ${filter === f ? "active" : ""}`}
            onClick={() => setParams(f === "all" ? {} : { filter: f })}
          >
            {filterLabel(t, f)}
          </button>
        ))}
      </div>

      {orders.length === 0 ? (
        <EmptyState title={t("orders_empty")} icon="🧾" />
      ) : (
        <div className="orders-list">
          {orders.map((o) => (
            <article key={o.id} className={`order-card ${o.flagged_for_review ? "flagged" : ""}`}>
              <header className="order-head">
                <div className="order-id">
                  <span className="muted small">{t("order_short_id")}</span>
                  <code dir="ltr">{o.id.slice(0, 8)}</code>
                </div>
                <Badge tone={STATUS_TONE[o.status] ?? "gray"}>{t(orderStatusKey(o.status))}</Badge>
                {o.flagged_for_review ? <Badge tone="red">{t("order_flagged")}</Badge> : null}
                <span className="order-total">{o.total_label}</span>
              </header>

              {o.flagged_for_review ? (
                <div className="order-flag">
                  {t(o.review_reason === "paid_after_expiry_out_of_stock" ? "order_flag_out_of_stock" : "order_flagged")}
                </div>
              ) : null}

              <div className="order-body">
                <div className="order-col">
                  <div className="section-title">{t("order_items")}</div>
                  <ul className="order-items">
                    {o.items.map((item, i) => (
                      <li key={i}>
                        <span>
                          {item.name} × {lang === "fa" ? toPersianDigits(item.quantity) : item.quantity}
                        </span>
                        <span>{item.line_total_label}</span>
                      </li>
                    ))}
                  </ul>
                  <div className="order-meta">
                    <div>
                      <span>{t("order_contact")}</span>
                      <span>{o.contact_name || "—"}</span>
                    </div>
                    {o.discount_percent > 0 ? (
                      <div>
                        <span>{t("cart_discount")}</span>
                        <span>{lang === "fa" ? toPersianDigits(o.discount_percent) : o.discount_percent}٪</span>
                      </div>
                    ) : null}
                    <div>
                      <span>{t("order_created")}</span>
                      <span>{formatDateTime(o.created_at, lang)}</span>
                    </div>
                    {o.status === "pending_payment" && o.expires_at ? (
                      <div>
                        <span>{t("order_expires")}</span>
                        <span>{formatDateTime(o.expires_at, lang)}</span>
                      </div>
                    ) : null}
                    {o.paid_at ? (
                      <div>
                        <span>{t("order_paid_at")}</span>
                        <span>{formatDateTime(o.paid_at, lang)}</span>
                      </div>
                    ) : null}
                    {o.fulfilled_at ? (
                      <div>
                        <span>{t("order_fulfilled_at")}</span>
                        <span>{formatDateTime(o.fulfilled_at, lang)}</span>
                      </div>
                    ) : null}
                    {o.cancelled_at ? (
                      <div>
                        <span>{t("order_cancelled_at")}</span>
                        <span>{formatDateTime(o.cancelled_at, lang)}</span>
                      </div>
                    ) : null}
                  </div>
                </div>

                <div className="order-col">
                  <div className="section-title">{t("order_delivery")}</div>
                  {o.recipient_name || o.shipping_address ? (
                    <div className="order-meta">
                      <div>
                        <span>{t("order_recipient")}</span>
                        <span>{o.recipient_name}</span>
                      </div>
                      <div>
                        <span>{t("order_phone")}</span>
                        <span dir="ltr">{lang === "fa" ? toPersianDigits(o.recipient_phone) : o.recipient_phone}</span>
                      </div>
                      {o.shipping_city ? (
                        <div>
                          <span>{t("order_city")}</span>
                          <span>{o.shipping_city}</span>
                        </div>
                      ) : null}
                      <div>
                        <span>{t("order_address")}</span>
                        <span>{o.shipping_address}</span>
                      </div>
                    </div>
                  ) : (
                    <div className="muted small">{t("order_no_delivery")}</div>
                  )}
                </div>
              </div>

              <footer className="order-actions">
                <Link className="btn btn-ghost btn-sm" to={`/inbox?c=${encodeURIComponent(o.conversation_id)}`}>
                  {t("order_open_conversation")}
                </Link>
                {isOwner && o.status === "pending_payment" ? (
                  <button
                    type="button"
                    className="btn btn-danger-ghost btn-sm"
                    disabled={busy === o.id}
                    onClick={() => setConfirm({ order: o, action: "cancel" })}
                  >
                    {t("order_cancel")}
                  </button>
                ) : null}
                {isOwner && o.status === "paid" ? (
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    disabled={busy === o.id}
                    onClick={() => setConfirm({ order: o, action: "fulfill" })}
                  >
                    {t("order_fulfill")}
                  </button>
                ) : null}
              </footer>
            </article>
          ))}
        </div>
      )}

      {confirm ? (
        <Modal
          title={confirm.action === "cancel" ? t("order_cancel") : t("order_fulfill")}
          onClose={() => setConfirm(null)}
          footer={
            <>
              <button type="button" className="btn btn-ghost" onClick={() => setConfirm(null)}>
                {t("cancel")}
              </button>
              <button
                type="button"
                className={`btn ${confirm.action === "cancel" ? "btn-danger-ghost" : "btn-primary"}`}
                disabled={busy === confirm.order.id}
                onClick={() => void runAction(confirm.order, confirm.action)}
              >
                {confirm.action === "cancel" ? t("order_cancel") : t("order_fulfill")}
              </button>
            </>
          }
        >
          <p className="muted">
            {confirm.action === "cancel" ? t("order_cancel_confirm") : t("order_fulfill_confirm")}
          </p>
        </Modal>
      ) : null}
    </div>
  );
}
