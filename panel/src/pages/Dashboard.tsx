import { useCallback, useState } from "react";
import { Link } from "react-router-dom";
import { api, errorMessage } from "../api";
import { tehranTodayISO } from "../appointments";
import { formatNumber, formatPercent, timeAgo, toPersianDigits } from "../format";
import { usePolling, useDocumentTitle } from "../hooks";
import { useI18n } from "../I18nProvider";
import { STAGES, stageKey, statusKey, STATUSES, channelKey } from "../stages";
import type { DiscountRequest, ReportsOverview } from "../types";
import { Badge, EmptyState, ErrorBox, Spinner } from "../ui";

export default function Dashboard() {
  const { t, lang } = useI18n();
  useDocumentTitle(t("dash_title"));
  const [overview, setOverview] = useState<ReportsOverview | null>(null);
  const [pending, setPending] = useState<DiscountRequest[]>([]);
  const [todayAppts, setTodayAppts] = useState<number | null>(null);
  const [error, setError] = useState("");
  const [loaded, setLoaded] = useState(false);

  const load = useCallback(async () => {
    try {
      const today = tehranTodayISO();
      const [ov, pd, ap] = await Promise.all([
        api.reportsOverview(),
        api.listDiscountRequests("pending"),
        api.listAppointments({ from: today, to: today, status: "booked" }),
      ]);
      setOverview(ov);
      setPending(pd.requests);
      setTodayAppts(ap.count);
      setError("");
    } catch (err) {
      setError(errorMessage(err, t("unknownError")));
    } finally {
      setLoaded(true);
    }
  }, [t]);

  usePolling(load, 15000);

  if (!loaded && !overview) return <Spinner label={t("loading")} />;
  if (!overview) {
    return (
      <div className="page">
        <ErrorBox message={error || t("unknownError")} onRetry={() => void load()} retryLabel={t("retry")} />
      </div>
    );
  }

  const maxStage = Math.max(1, ...STAGES.map((s) => overview.by_stage[s] ?? 0));
  const num = (n: number) => formatNumber(n, lang);
  const pct = (n: number) => formatPercent(n, lang);

  const cards: { label: string; value: string; sub?: string; tone?: string; to?: string }[] = [
    { label: t("stat_total"), value: num(overview.total_conversations) },
    { label: t("stat_conversion"), value: pct(overview.conversion_rate), tone: "accent" },
    { label: t("stat_paid"), value: pct(overview.paid_rate) },
    { label: t("stat_handoff"), value: pct(overview.handoff_rate) },
    { label: t("stat_revenue"), value: lang === "fa" ? overview.revenue_label : `${num(overview.revenue_toman)} Toman`, tone: "accent" },
    { label: t("stat_orders"), value: num(overview.orders_paid), sub: t("stat_of", { total: num(overview.orders_total) }) },
    { label: t("stat_pending_discounts"), value: num(overview.pending_discounts), tone: overview.pending_discounts > 0 ? "warn" : undefined },
    { label: t("stat_followups"), value: num(overview.follow_ups_30d) },
    ...(todayAppts === null
      ? []
      : [{ label: t("dashboard_appointments_today"), value: num(todayAppts), sub: t("dashboard_appointments_today_hint"), to: "/appointments" }]),
  ];

  return (
    <div className="page">
      <header className="page-head">
        <div>
          <h1>{t("dash_title")}</h1>
          <p className="muted">{t("dash_subtitle")}</p>
        </div>
        <button type="button" className="btn btn-ghost" onClick={() => void load()}>
          ↻ {t("refresh")}
        </button>
      </header>

      {error ? <ErrorBox message={error} /> : null}

      <section className="stat-grid">
        {cards.map((c) => {
          const inner = (
            <>
              <div className="stat-label">{c.label}</div>
              <div className="stat-value">{c.value}</div>
              {c.sub ? <div className="stat-sub">{c.sub}</div> : null}
            </>
          );
          return c.to ? (
            <Link key={c.label} to={c.to} className={`stat-card stat-link ${c.tone ? `stat-${c.tone}` : ""}`}>
              {inner}
            </Link>
          ) : (
            <div key={c.label} className={`stat-card ${c.tone ? `stat-${c.tone}` : ""}`}>
              {inner}
            </div>
          );
        })}
      </section>

      <div className="grid-2">
        <section className="card">
          <h3>{t("funnel_title")}</h3>
          <div className="funnel">
            {STAGES.map((stage) => {
              const count = overview.by_stage[stage] ?? 0;
              const width = Math.round((count / maxStage) * 100);
              return (
                <div key={stage} className="funnel-row">
                  <div className="funnel-label">{t(stageKey(stage))}</div>
                  <div className="funnel-track">
                    <div className={`funnel-bar funnel-${stage}`} style={{ width: `${count === 0 ? 0 : Math.max(width, 6)}%` }} />
                  </div>
                  <div className="funnel-count">{num(count)}</div>
                </div>
              );
            })}
          </div>
        </section>

        <section className="card">
          <h3>{t("by_status_title")}</h3>
          <div className="status-grid">
            {STATUSES.map((status) => {
              const count = overview.by_status[status] ?? 0;
              const share = overview.total_conversations > 0 ? (count / overview.total_conversations) * 100 : 0;
              return (
                <div key={status} className={`status-tile status-${status}`}>
                  <div className="status-count">{num(count)}</div>
                  <div className="status-name">{t(statusKey(status))}</div>
                  <div className="status-share">{pct(share)}</div>
                </div>
              );
            })}
          </div>
        </section>
      </div>

      <div className="grid-2">
        <section className="card">
          <h3>{t("by_channel_title")}</h3>
          {overview.sales_by_channel.length === 0 ? (
            <EmptyState title={t("no_channel_data")} />
          ) : (
            <div className="table-wrap">
              <table className="table">
                <thead>
                  <tr>
                    <th>{t("col_channel")}</th>
                    <th>{t("col_conversations")}</th>
                    <th>{t("col_paid_orders")}</th>
                    <th>{t("col_revenue")}</th>
                    <th>{t("col_share")}</th>
                  </tr>
                </thead>
                <tbody>
                  {overview.sales_by_channel.map((row) => (
                    <tr key={row.channel}>
                      <td>{t(channelKey(row.channel))}</td>
                      <td>{num(row.conversations)}</td>
                      <td>{num(row.paid_orders)}</td>
                      <td>{lang === "fa" ? row.revenue_label : `${num(row.revenue_toman)} Toman`}</td>
                      <td>
                        <div className="share-cell">
                          <div className="share-track">
                            <div className="share-bar" style={{ width: `${Math.min(100, row.share_percent)}%` }} />
                          </div>
                          <span>{pct(row.share_percent)}</span>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>

        <section className="card">
          <h3>{t("pending_title")}</h3>
          {pending.length === 0 ? (
            <EmptyState title={t("pending_empty")} icon="✓" />
          ) : (
            <ul className="pending-list">
              {pending.map((req) => (
                <li key={req.id} className="pending-item">
                  <div className="pending-main">
                    <div className="pending-top">
                      <strong>{req.contact_name || "—"}</strong>
                      <Badge tone="amber">{lang === "fa" ? `${toPersianDigits(req.requested_percent)}٪` : `${req.requested_percent}%`}</Badge>
                    </div>
                    <div className="pending-reason">{req.reason || "—"}</div>
                    <div className="muted small">{timeAgo(req.created_at, lang)}</div>
                  </div>
                  <Link className="btn btn-primary btn-sm" to={`/inbox?c=${encodeURIComponent(req.conversation_id)}`}>
                    {t("go_to_inbox")}
                  </Link>
                </li>
              ))}
            </ul>
          )}
        </section>
      </div>
    </div>
  );
}
