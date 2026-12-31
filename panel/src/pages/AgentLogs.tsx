import { useCallback, useMemo, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { api, errorMessage } from "../api";
import { EventFlowGraph, LiveEventWorkflow } from "../components/EventFlowGraph";
import { countEventTypes, eventTone } from "../eventGraph";
import { formatDateTime, formatNumber, shortText, timeAgo } from "../format";
import { useDocumentTitle, usePolling } from "../hooks";
import { useI18n } from "../I18nProvider";
import type { AgentEvent, AgentRunDetail, RunSummary } from "../types";
import { Badge, EmptyState, ErrorBox, Modal, Spinner, type BadgeTone } from "../ui";

const RUN_TONE: Record<string, BadgeTone> = { processing: "amber", completed: "green", failed: "red" };

const EVENT_TYPES = [
  "tool_call",
  "decision",
  "guard_violation",
  "agent_reply",
  "agent_error",
  "auto_handoff",
  "handoff",
  "stt_transcribed",
  "stt_error",
  "order_placed",
  "payment_link_created",
  "payment_paid",
  "appointment_booked",
  "appointment_cancelled",
  "appointment_reminder",
  "order_expired",
  "discount_requested",
  "discount_auto_approved",
  "discount_approved",
  "discount_rejected",
  "follow_up",
  "tool_rate_limited",
];

function pretty(payload: unknown): string {
  if (payload === null || payload === undefined || payload === "") return "";
  if (typeof payload === "string") {
    try {
      return JSON.stringify(JSON.parse(payload), null, 2);
    } catch {
      return payload;
    }
  }
  try {
    return JSON.stringify(payload, null, 2);
  } catch {
    return String(payload);
  }
}

export default function AgentLogs() {
  const { t, lang } = useI18n();
  useDocumentTitle(t("logs_title"));

  const [searchParams, setSearchParams] = useSearchParams();
  const conversationId = searchParams.get("conversation") ?? "";

  const [tab, setTab] = useState<"runs" | "events">(searchParams.get("tab") === "events" ? "events" : "runs");
  const [runs, setRuns] = useState<RunSummary[]>([]);
  const [runsLoaded, setRunsLoaded] = useState(false);
  const [events, setEvents] = useState<AgentEvent[]>([]);
  const [eventsLoaded, setEventsLoaded] = useState(false);
  const [typeFilter, setTypeFilter] = useState("");
  const [error, setError] = useState("");

  const [runDetail, setRunDetail] = useState<AgentRunDetail | null>(null);
  const [runLoading, setRunLoading] = useState(false);
  const eventCounts = useMemo(() => countEventTypes(events), [events]);
  const maxEventCount = Math.max(1, ...eventCounts.map((row) => row.count));

  const loadRuns = useCallback(async () => {
    try {
      const res = await api.listAgentRuns({ conversation_id: conversationId || undefined, limit: 80 });
      setRuns(res.runs);
      setError("");
    } catch (err) {
      setError(errorMessage(err, t("unknownError")));
    } finally {
      setRunsLoaded(true);
    }
  }, [conversationId, t]);

  const loadEvents = useCallback(async () => {
    try {
      const res = await api.listAgentLogs({ conversation_id: conversationId || undefined, type: typeFilter || undefined, limit: 150 });
      setEvents(res.events);
      setError("");
    } catch (err) {
      setError(errorMessage(err, t("unknownError")));
    } finally {
      setEventsLoaded(true);
    }
  }, [conversationId, typeFilter, t]);

  usePolling(loadRuns, tab === "runs" ? 10000 : 3000, true);
  usePolling(loadEvents, 3000, tab === "events");

  function selectTab(next: "runs" | "events") {
    setTab(next);
    const params = new URLSearchParams(searchParams);
    if (next === "events") params.set("tab", "events");
    else params.delete("tab");
    setSearchParams(params, { replace: true });
  }

  const liveHref = `/logs/live${conversationId ? `?conversation=${encodeURIComponent(conversationId)}` : ""}`;

  async function openRun(id: string) {
    setRunLoading(true);
    setRunDetail(null);
    try {
      const res = await api.getAgentRun(id);
      setRunDetail(res);
    } catch (err) {
      setError(errorMessage(err, t("unknownError")));
    } finally {
      setRunLoading(false);
    }
  }

  function clearConversationFilter() {
    setSearchParams({});
  }

  return (
    <div className="page">
      <header className="page-head">
        <div>
          <h1>{t("logs_title")}</h1>
          <p className="muted">{t("logs_subtitle")}</p>
        </div>
        <button type="button" className="btn btn-ghost" onClick={() => void (tab === "runs" ? loadRuns() : loadEvents())}>
          ↻ {t("refresh")}
        </button>
      </header>

      <div className="toolbar">
        <div className="tabs tabs-inline" role="tablist">
          <button type="button" role="tab" aria-selected={tab === "runs"} className={`tab ${tab === "runs" ? "active" : ""}`} onClick={() => selectTab("runs")}>
            {t("tab_runs")}
          </button>
          <button type="button" role="tab" aria-selected={tab === "events"} className={`tab ${tab === "events" ? "active" : ""}`} onClick={() => selectTab("events")}>
            {t("tab_events")}
          </button>
        </div>
        {conversationId ? (
          <span className="filter-chip">
            {t("log_filtered_by_conversation")}
            <button type="button" className="chip-x" onClick={clearConversationFilter} aria-label={t("log_clear_filter")}>✕</button>
          </span>
        ) : null}
        {tab === "events" ? (
          <select className="select" value={typeFilter} onChange={(e) => setTypeFilter(e.target.value)} aria-label={t("log_filter_type")}>
            <option value="">{t("log_all_types")}</option>
            {EVENT_TYPES.map((type) => (
              <option key={type} value={type}>{type}</option>
            ))}
          </select>
        ) : null}
      </div>

      {error ? <ErrorBox message={error} /> : null}

      {tab === "runs" ? (
        <section className="card">
          {!runsLoaded ? (
            <Spinner label={t("loading")} />
          ) : runs.length === 0 ? (
            <EmptyState title={t("logs_empty_runs")} icon="🧠" />
          ) : (
            <div className="table-wrap">
              <table className="table">
                <thead>
                  <tr>
                    <th>{t("log_time")}</th>
                    <th>{t("log_contact")}</th>
                    <th>{t("run_status")}</th>
                    <th>{t("run_provider")}</th>
                    <th>{t("run_attempts")}</th>
                    <th>{t("run_inbound")}</th>
                    <th />
                  </tr>
                </thead>
                <tbody>
                  {runs.map((run) => (
                    <tr key={run.id}>
                      <td className="nowrap" title={formatDateTime(run.started_at, lang)}>{timeAgo(run.started_at, lang)}</td>
                      <td>{run.contact_name || "—"}</td>
                      <td>
                        <Badge tone={RUN_TONE[run.status] ?? "gray"}>{t(`run_status_${run.status}`)}</Badge>
                      </td>
                      <td className="nowrap"><span dir="ltr">{run.provider}{run.model ? ` · ${run.model}` : ""}</span></td>
                      <td>{run.attempts}</td>
                      <td className="preview-cell">
                        {shortText(run.inbound_preview, 70) || "—"}
                        {run.error ? <div className="run-error-text">{shortText(run.error, 90)}</div> : null}
                      </td>
                      <td className="nowrap">
                        <button type="button" className="btn btn-ghost btn-sm" onClick={() => void openRun(run.id)}>{t("run_detail")}</button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
      ) : (
        <section className="card">
          {!eventsLoaded ? (
            <Spinner label={t("loading")} />
          ) : (
            <>
              <LiveEventWorkflow events={events} runs={runs} fullPageHref={liveHref} />
              {events.length === 0 ? (
                <EmptyState title={t("logs_empty_events")} icon="📜" />
              ) : (
                <>
              <div className="event-chart">
                <div className="event-chart-head">
                  <div>
                    <div className="section-title">{t("logs_event_chart")}</div>
                    <div className="muted small">{t("logs_event_chart_hint")}</div>
                  </div>
                  <span className="muted small">{t("logs_event_total", { total: formatNumber(events.length, lang) })}</span>
                </div>
                <div className="event-bars">
                  {eventCounts.map((row) => {
                    const active = typeFilter === row.type;
                    const tone = eventTone(row.type);
                    return (
                      <button
                        type="button"
                        key={row.type}
                        className={`event-bar-row ${active ? "active" : ""}`}
                        onClick={() => setTypeFilter(active ? "" : row.type)}
                        aria-pressed={active}
                        title={row.type}
                      >
                        <span className="event-bar-label"><Badge tone={tone}>{row.type}</Badge></span>
                        <span className="event-bar-track">
                          <span
                            className={`event-bar-fill event-fill-${tone}`}
                            style={{ width: `${row.count === 0 ? 0 : Math.max(4, Math.round((row.count / maxEventCount) * 100))}%` }}
                          />
                        </span>
                        <span className="event-bar-count">{formatNumber(row.count, lang)}</span>
                      </button>
                    );
                  })}
                </div>
              </div>
              <div className="table-wrap">
                <table className="table">
                  <thead>
                    <tr>
                      <th>{t("log_time")}</th>
                      <th>{t("log_contact")}</th>
                      <th>{t("log_type")}</th>
                      <th>{t("log_tool")}</th>
                      <th>{t("log_payload")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {events.map((ev) => {
                      const text = pretty(ev.payload);
                      return (
                        <tr key={ev.id}>
                          <td className="nowrap" title={formatDateTime(ev.created_at, lang)}>{timeAgo(ev.created_at, lang)}</td>
                          <td>{ev.contact_name || "—"}</td>
                          <td><Badge tone={eventTone(ev.type)}>{ev.type}</Badge></td>
                          <td className="nowrap"><span dir="ltr">{ev.tool_name || "—"}</span></td>
                          <td className="payload-cell">
                            {text ? (
                              <details>
                                <summary>{shortText(text.replace(/\s+/g, " "), 80)}</summary>
                                <pre className="payload-pre" dir="ltr">{text}</pre>
                              </details>
                            ) : (
                              <span className="muted">{t("log_no_payload")}</span>
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
                </>
              )}
            </>
          )}
        </section>
      )}

      {runLoading ? <Spinner label={t("loading")} /> : null}
      {runDetail ? (
        <Modal title={t("run_detail")} onClose={() => setRunDetail(null)} wide>
          <div className="run-meta">
            <div><span className="muted">{t("run_status")}</span><Badge tone={RUN_TONE[runDetail.run.status] ?? "gray"}>{t(`run_status_${runDetail.run.status}`)}</Badge></div>
            <div><span className="muted">{t("log_contact")}</span><strong>{runDetail.run.contact_name || "—"}</strong></div>
            <div><span className="muted">{t("run_provider")}</span><span dir="ltr">{runDetail.run.provider}</span></div>
            <div><span className="muted">{t("run_model")}</span><span dir="ltr">{runDetail.run.model || "—"}</span></div>
            <div><span className="muted">{t("run_attempts")}</span><span>{runDetail.run.attempts}</span></div>
            <div><span className="muted">{t("run_started")}</span><span>{formatDateTime(runDetail.run.started_at, lang)}</span></div>
            <div><span className="muted">{t("run_finished")}</span><span>{formatDateTime(runDetail.run.finished_at, lang)}</span></div>
          </div>
          {runDetail.run.inbound_preview ? (
            <div className="run-inbound">
              <div className="section-title">{t("run_inbound")}</div>
              <div>{runDetail.run.inbound_preview}</div>
            </div>
          ) : null}
          {runDetail.run.error ? <div className="error-box">{runDetail.run.error}</div> : null}
          <div className="section-title">{t("run_events")} ({runDetail.events.length})</div>
          {runDetail.events.length === 0 ? (
            <div className="muted small">{t("logs_empty_events")}</div>
          ) : (
            <>
              <EventFlowGraph events={runDetail.events} />
              <ol className="event-timeline">
                {runDetail.events.map((ev) => (
                  <li key={ev.id}>
                    <div className="event-head">
                      <Badge tone={eventTone(ev.type)}>{ev.type}</Badge>
                      {ev.tool_name ? <span dir="ltr" className="event-tool">{ev.tool_name}</span> : null}
                      <span className="muted small">{formatDateTime(ev.created_at, lang)}</span>
                    </div>
                    {pretty(ev.payload) ? <pre className="payload-pre" dir="ltr">{pretty(ev.payload)}</pre> : null}
                  </li>
                ))}
              </ol>
            </>
          )}
        </Modal>
      ) : null}
    </div>
  );
}
