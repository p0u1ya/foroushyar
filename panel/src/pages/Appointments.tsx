import { useCallback, useMemo, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { api, errorMessage } from "../api";
import { addDaysISO, groupByDate, jalaliDayLabel, startOfWeekISO, tehranTodayISO, weekDates } from "../appointments";
import { useDocumentTitle, usePolling } from "../hooks";
import { useI18n } from "../I18nProvider";
import { appointmentStatusKey } from "../stages";
import type { Appointment, AppointmentStatus } from "../types";
import { Badge, EmptyState, ErrorBox, Modal, Spinner, useToast } from "../ui";

const STATUS_TONE: Record<AppointmentStatus, "green" | "blue" | "gray"> = {
  booked: "green",
  completed: "blue",
  cancelled: "gray",
};

type StatusFilter = "all" | AppointmentStatus;
const FILTERS: StatusFilter[] = ["all", "booked", "completed", "cancelled"];

export default function Appointments() {
  const { t, lang } = useI18n();
  const toast = useToast();
  useDocumentTitle(t("appointments_title"));
  const [params, setParams] = useSearchParams();

  const today = tehranTodayISO();
  const weekStart = params.get("week") || startOfWeekISO(today);
  const rawStatus = params.get("status") || "all";
  const statusFilter: StatusFilter = (FILTERS as string[]).includes(rawStatus) ? (rawStatus as StatusFilter) : "all";
  const dates = useMemo(() => weekDates(weekStart), [weekStart]);

  const [items, setItems] = useState<Appointment[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState<string | null>(null);
  const [confirm, setConfirm] = useState<{ appt: Appointment; action: "cancel" | "complete" } | null>(null);

  const load = useCallback(async () => {
    try {
      const res = await api.listAppointments({
        from: dates[0],
        to: dates[6],
        ...(statusFilter === "all" ? {} : { status: statusFilter }),
      });
      setItems(res.appointments);
      setError("");
    } catch (err) {
      setError(errorMessage(err, t("unknownError")));
    } finally {
      setLoaded(true);
    }
  }, [dates, statusFilter, t]);

  usePolling(load, 20000);

  const grouped = useMemo(() => groupByDate(items, dates), [items, dates]);

  function setQuery(next: { week?: string | null; status?: string | null }) {
    const merged = new URLSearchParams(params);
    for (const [key, value] of Object.entries(next)) {
      if (value) merged.set(key, value);
      else merged.delete(key);
    }
    setParams(merged);
  }

  async function runAction(appt: Appointment, action: "cancel" | "complete") {
    setBusy(appt.id);
    try {
      if (action === "cancel") {
        await api.cancelAppointment(appt.id);
        toast.push(t("appt_cancelled_toast"), "ok");
      } else {
        await api.completeAppointment(appt.id);
        toast.push(t("appt_completed_toast"), "ok");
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
          <h1>{t("appointments_title")}</h1>
          <p className="muted">{t("appointments_subtitle")}</p>
        </div>
        <button type="button" className="btn btn-ghost" onClick={() => void load()}>
          ↻ {t("appointments_refresh")}
        </button>
      </header>

      {error ? <ErrorBox message={error} onRetry={() => void load()} retryLabel={t("retry")} /> : null}

      <div className="appt-toolbar">
        <div className="appt-weeknav">
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setQuery({ week: addDaysISO(weekStart, -7) })}>
            › {t("appointments_prev_week")}
          </button>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setQuery({ week: null })}>
            {t("appointments_this_week")}
          </button>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setQuery({ week: addDaysISO(weekStart, 7) })}>
            {t("appointments_next_week")} ‹
          </button>
          <span className="appt-range muted small">
            {jalaliDayLabel(dates[0], lang)} — {jalaliDayLabel(dates[6], lang)}
          </span>
        </div>
        <div className="tabs tabs-inline appt-tabs" role="tablist">
          {FILTERS.map((f) => (
            <button
              key={f}
              type="button"
              role="tab"
              aria-selected={statusFilter === f}
              className={`tab ${statusFilter === f ? "active" : ""}`}
              onClick={() => setQuery({ status: f === "all" ? null : f })}
            >
              {f === "all" ? t("appointments_filter_all") : t(appointmentStatusKey(f))}
            </button>
          ))}
        </div>
      </div>

      {items.length === 0 ? (
        <EmptyState title={t("appointments_empty")} icon="📅" />
      ) : (
        <div className="week-grid">
          {dates.map((date) => (
            <section key={date} className={`week-day ${date === today ? "today" : ""}`}>
              <header className="week-day-head">
                <span className="week-day-name">{jalaliDayLabel(date, lang)}</span>
                {date === today ? <span className="week-day-today">{t("appointments_today")}</span> : null}
              </header>
              <div className="week-day-body">
                {grouped[date].length === 0 ? (
                  <div className="muted small week-day-empty">—</div>
                ) : (
                  grouped[date].map((a) => (
                    <article key={a.id} className={`appt-card appt-${a.status}`}>
                      <div className="appt-top">
                        <span className="appt-time">{a.time_label}</span>
                        <Badge tone={STATUS_TONE[a.status] ?? "gray"}>{t(appointmentStatusKey(a.status))}</Badge>
                      </div>
                      <div className="appt-service">{a.service_name}</div>
                      <div className="appt-contact muted small">{a.contact_name}</div>
                      <div className="appt-price small">{a.price_label}</div>
                      {a.status === "booked" && a.reminder_sent_at ? (
                        <div className="appt-note muted small">🔔 {t("appt_reminded")}</div>
                      ) : null}
                      {a.status === "cancelled" ? (
                        <div className="appt-note muted small">
                          {t(a.cancelled_by === "customer" ? "appt_cancelled_by_customer" : "appt_cancelled_by_owner")}
                        </div>
                      ) : null}
                      <div className="appt-actions">
                        <Link className="btn btn-ghost btn-sm" to={`/inbox?c=${encodeURIComponent(a.conversation_id)}`}>
                          {t("appt_open_conversation")}
                        </Link>
                        {a.status === "booked" ? (
                          <>
                            <button
                              type="button"
                              className="btn btn-primary btn-sm"
                              disabled={busy === a.id}
                              onClick={() => setConfirm({ appt: a, action: "complete" })}
                            >
                              {t("appt_complete")}
                            </button>
                            <button
                              type="button"
                              className="btn btn-danger-ghost btn-sm"
                              disabled={busy === a.id}
                              onClick={() => setConfirm({ appt: a, action: "cancel" })}
                            >
                              {t("appt_cancel")}
                            </button>
                          </>
                        ) : null}
                      </div>
                    </article>
                  ))
                )}
              </div>
            </section>
          ))}
        </div>
      )}

      {confirm ? (
        <Modal
          title={confirm.action === "cancel" ? t("appt_cancel") : t("appt_complete")}
          onClose={() => setConfirm(null)}
          footer={
            <>
              <button type="button" className="btn btn-ghost" onClick={() => setConfirm(null)}>
                {t("cancel")}
              </button>
              <button
                type="button"
                className={`btn ${confirm.action === "cancel" ? "btn-danger-ghost" : "btn-primary"}`}
                disabled={busy === confirm.appt.id}
                onClick={() => void runAction(confirm.appt, confirm.action)}
              >
                {confirm.action === "cancel" ? t("appt_cancel") : t("appt_complete")}
              </button>
            </>
          }
        >
          <p className="muted">{confirm.action === "cancel" ? t("appt_cancel_confirm") : t("appt_complete_confirm")}</p>
        </Modal>
      ) : null}
    </div>
  );
}
