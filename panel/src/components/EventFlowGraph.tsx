import { useEffect, useMemo, useRef, useState } from "react";
import { Link } from "react-router-dom";
import {
  LIVE_FULL_LANE_MAX_EVENTS,
  LIVE_FULL_MAX_LANES,
  LIVE_LANE_MAX_EVENTS,
  LIVE_MAX_LANES,
  eventAction,
  eventDetail,
  eventFacts,
  eventGapMs,
  eventTone,
  fitLiveEventGraph,
  formatClock,
  formatGap,
  groupLiveWorkflows,
  layoutEventGraph,
  layoutLiveEventGraph,
  type EventGraphNodeLayout,
  type LiveEventGraphLane,
  type LiveRunRef,
} from "../eventGraph";
import { formatDateTime, formatNumber } from "../format";
import type { Lang } from "../i18n";
import { useI18n } from "../I18nProvider";
import type { AgentEvent } from "../types";

function iconPath(type: string): string {
  switch (type) {
    case "tool_call":
      return "M8 7l-5 5 5 5M16 7l5 5-5 5";
    case "decision":
      return "M4 12h5l4-6h7M9 12l4 6h7";
    case "guard_violation":
      return "M12 3l7 3v6c0 4-2.8 7-7 8-4.2-1-7-4-7-8V6z";
    case "agent_reply":
      return "M4 6h16v11H9l-5 4z";
    case "handoff":
    case "auto_handoff":
      return "M4 12h13M12 7l5 5-5 5";
    case "order_placed":
    case "order_expired":
      return "M4 7l8-4 8 4-8 4zM4 7v10l8 4 8-4V7";
    case "payment_link_created":
    case "payment_paid":
      return "M3 7h18v10H3zM3 10h18";
    case "appointment_booked":
    case "appointment_cancelled":
    case "appointment_reminder":
      return "M4 6h16v14H4zM8 3v5M16 3v5M4 10h16";
    case "discount_requested":
    case "discount_approved":
    case "discount_rejected":
    case "discount_auto_approved":
      return "M20 12l-8 8-9-9V3h8zM7 7h.01";
    case "agent_error":
    case "stt_error":
    case "tool_rate_limited":
      return "M12 4l9 16H3zM12 10v4M12 17h.01";
    case "stt_transcribed":
      return "M12 4a3 3 0 013 3v5a3 3 0 01-6 0V7a3 3 0 013-3zM5 11a7 7 0 0014 0M12 18v3";
    case "follow_up":
      return "M4 6h16v12H4zM4 7l8 6 8-6";
    default:
      return "M12 9a3 3 0 100 6 3 3 0 000-6z";
  }
}

function EventNodeCard({
  event: ev,
  index,
  x,
  y,
  width,
  height,
  inPort,
  outPort,
  active = false,
  onDetailShow,
  onDetailHide,
}: {
  event: AgentEvent;
  index: number;
  x: number;
  y: number;
  width: number;
  height: number;
  inPort: boolean;
  outPort: boolean;
  active?: boolean;
  onDetailShow?: () => void;
  onDetailHide?: () => void;
}) {
  const { lang } = useI18n();
  const tone = eventTone(ev.type);
  const action = eventAction(ev.payload);
  const detail = eventDetail(ev.payload);
  const title = ev.tool_name || action || detail || ev.type;
  let subtitle = "";
  if (title !== ev.type) {
    subtitle = ev.type === "decision" && detail && detail !== title ? `${ev.type} · ${detail}` : ev.type;
  }
  const tooltip = `${ev.type}${ev.tool_name ? ` · ${ev.tool_name}` : ""}${detail ? ` · ${detail}` : ""} · ${ev.created_at}`;
  const interactive = Boolean(onDetailShow);
  return (
    <div
      className={`event-node event-node-${tone}${active ? " event-node-active" : ""}`}
      style={{ left: x, top: y, width, height }}
      title={interactive ? undefined : tooltip}
      tabIndex={interactive ? 0 : undefined}
      role={interactive ? "button" : undefined}
      aria-label={interactive ? tooltip : undefined}
      aria-pressed={interactive ? active : undefined}
      onFocus={onDetailShow}
      onBlur={onDetailHide}
      onMouseEnter={onDetailShow}
      onMouseLeave={(e) => {
        if (document.activeElement !== e.currentTarget) onDetailHide?.();
      }}
      onClick={onDetailShow}
    >
      {inPort ? <span className="event-port event-port-in" aria-hidden="true" /> : null}
      {outPort ? <span className="event-port event-port-out" aria-hidden="true" /> : null}
      <span className="event-node-icon" aria-hidden="true">
        <svg
          viewBox="0 0 24 24"
          width="18"
          height="18"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
        >
          <path d={iconPath(ev.type)} />
        </svg>
      </span>
      <div className="event-node-body">
        <div className="event-node-title">{title}</div>
        {subtitle ? <div className="event-node-sub">{subtitle}</div> : null}
        <div className="event-node-meta">
          <span>{formatClock(ev.created_at, lang)}</span>
          <span className="event-node-step">#{index + 1}</span>
        </div>
      </div>
    </div>
  );
}

function GraphEdges({
  lanes,
  width,
  height,
  lang,
}: {
  lanes: Pick<LiveEventGraphLane, "nodes" | "events" | "processingSlot" | "waitingSlot">[];
  width: number;
  height: number;
  lang: Lang;
}) {
  const edgeGeometry = (
    prev: Pick<EventGraphNodeLayout, "x" | "y" | "width" | "height">,
    next: Pick<EventGraphNodeLayout, "x" | "y" | "width" | "height">,
  ) => {
    const sameRow = Math.abs(prev.y - next.y) < 1;
    if (sameRow) {
      const startX = prev.x + prev.width;
      const startY = prev.y + prev.height / 2;
      const endX = next.x;
      const endY = next.y + next.height / 2;
      const curve = Math.max(24, Math.abs(endX - startX) / 2);
      return {
        path: `M ${startX} ${startY} C ${startX + curve} ${startY}, ${endX - curve} ${endY}, ${endX} ${endY}`,
        labelX: (startX + endX) / 2,
        labelY: startY,
      };
    }
    const cx = prev.x + prev.width / 2;
    const startY = prev.y + prev.height;
    const endY = next.y;
    const curve = Math.max(24, Math.abs(endY - startY) / 2);
    return {
      path: `M ${cx} ${startY} C ${cx} ${startY + curve}, ${cx} ${endY - curve}, ${cx} ${endY}`,
      labelX: cx,
      labelY: (startY + endY) / 2,
    };
  };
  return (
    <svg
      className="event-canvas-edges"
      width={width}
      height={height}
      viewBox={`0 0 ${width} ${height}`}
      aria-hidden="true"
    >
      <defs>
        <marker
          id="event-flow-arrow"
          viewBox="0 0 10 10"
          refX="8"
          refY="5"
          markerWidth="6"
          markerHeight="6"
          orient="auto-start-reverse"
        >
          <path d="M 0 0 L 10 5 L 0 10 z" className="event-arrow-head" />
        </marker>
      </defs>
      {lanes.flatMap((lane) => {
        const edges = lane.nodes.slice(1).map((node, edgeIndex) => {
          const prev = lane.nodes[edgeIndex];
          const geom = edgeGeometry(prev, node);
          const gap = eventGapMs(lane.events[edgeIndex], node.event);
          const label = gap !== null ? formatGap(gap, lang) : "";
          const pillWidth = Math.max(38, label.length * 6.4 + 14);
          return (
            <g key={`${prev.event.id}-${node.event.id}`}>
              <path className="event-edge-path" d={geom.path} markerEnd="url(#event-flow-arrow)" />
              {label ? (
                <g transform={`translate(${geom.labelX}, ${geom.labelY})`}>
                  <rect className="event-edge-pill" x={-pillWidth / 2} y={-9} width={pillWidth} height={18} rx={9} />
                  <text className="event-edge-text" textAnchor="middle" dominantBaseline="central">
                    {label}
                  </text>
                </g>
              ) : null}
            </g>
          );
        });
        if (lane.processingSlot && lane.nodes.length > 0) {
          const prev = lane.nodes[lane.nodes.length - 1];
          edges.push(
            <g key={`${prev.event.id}-processing`}>
              <path
                className="event-edge-path"
                d={edgeGeometry(prev, lane.processingSlot).path}
                markerEnd="url(#event-flow-arrow)"
              />
            </g>,
          );
        }
        if (lane.waitingSlot && lane.nodes.length > 0) {
          const prev = lane.nodes[lane.nodes.length - 1];
          edges.push(
            <g key={`${prev.event.id}-waiting`}>
              <path
                className="event-edge-path"
                d={edgeGeometry(prev, lane.waitingSlot).path}
                markerEnd="url(#event-flow-arrow)"
              />
            </g>,
          );
        }
        return edges;
      })}
    </svg>
  );
}

/**
 * n8n-style workflow canvas for a single run's events in persisted order.
 */
export function EventFlowGraph({ events }: { events: AgentEvent[] }) {
  const { t, lang } = useI18n();
  if (events.length === 0) return null;
  const layout = layoutEventGraph(events);

  return (
    <div className="event-graph-box">
      <div className="section-title">{t("run_event_graph")}</div>
      <div className="event-canvas" dir="ltr">
        <div className="event-canvas-inner" style={{ width: layout.width, height: layout.height }}>
          <GraphEdges
            lanes={[{ nodes: layout.nodes, events }]}
            width={layout.width}
            height={layout.height}
            lang={lang}
          />
          {layout.nodes.map((node: EventGraphNodeLayout, idx) => (
            <EventNodeCard
              key={node.event.id}
              event={node.event}
              index={idx}
              x={node.x}
              y={node.y}
              width={node.width}
              height={node.height}
              inPort={idx > 0}
              outPort={idx < layout.nodes.length - 1}
            />
          ))}
        </div>
      </div>
    </div>
  );
}

/**
 * Live n8n-style workflow across currently active conversations. Only
 * in-progress runs and conversations with fresh events appear; each lane shows
 * the latest run's process, not full history.
 */
export function LiveEventWorkflow({
  events,
  runs = [],
  fullPage = false,
  fullPageHref = "/logs/live",
}: {
  events: AgentEvent[];
  runs?: LiveRunRef[];
  fullPage?: boolean;
  fullPageHref?: string;
}) {
  const { t, lang } = useI18n();
  const groups = useMemo(
    () =>
      groupLiveWorkflows(events, {
        runs,
        maxLanes: fullPage ? LIVE_FULL_MAX_LANES : LIVE_MAX_LANES,
        maxEventsPerLane: fullPage ? LIVE_FULL_LANE_MAX_EVENTS : LIVE_LANE_MAX_EVENTS,
      }),
    [events, runs, fullPage],
  );
  const baseLayout = useMemo(() => layoutLiveEventGraph(groups), [groups]);
  const scrollRef = useRef<HTMLDivElement>(null);
  const lastId = useMemo(() => events.reduce((max, ev) => Math.max(max, ev.id), 0), [events]);
  const prevState = useRef({ lastId: 0, width: 0 });
  const [canvasSize, setCanvasSize] = useState({ width: 0, height: 0 });
  const [focusedId, setFocusedId] = useState<number | null>(null);
  const fitted = useMemo(
    () =>
      fullPage && canvasSize.width > 0 && canvasSize.height > 0
        ? fitLiveEventGraph(groups, canvasSize.width, canvasSize.height)
        : { layout: baseLayout, scale: 1, columns: 0 },
    [fullPage, groups, canvasSize.width, canvasSize.height, baseLayout],
  );
  const layout = fitted.layout;
  const fitScale = fullPage ? fitted.scale : 1;
  const focusedNode = useMemo(() => {
    if (focusedId === null) return null;
    for (const lane of layout.lanes) {
      const match = lane.nodes.find((node) => node.event.id === focusedId);
      if (match) return match;
    }
    return null;
  }, [focusedId, layout]);

  useEffect(() => {
    const el = scrollRef.current;
    if (!el) return;
    const prev = prevState.current;
    if (prev.lastId === lastId && prev.width === layout.width) return;
    const nearRight =
      prev.lastId === 0 ||
      lastId < prev.lastId ||
      el.scrollWidth - el.scrollLeft - el.clientWidth < 160;
    prevState.current = { lastId, width: layout.width };
    if (nearRight) el.scrollLeft = el.scrollWidth;
  }, [lastId, layout.width]);

  useEffect(() => {
    if (!fullPage) return;
    const el = scrollRef.current;
    if (!el) return;
    const update = () => {
      const next = { width: el.clientWidth, height: el.clientHeight };
      setCanvasSize((prev) => (prev.width === next.width && prev.height === next.height ? prev : next));
    };
    update();
    if (typeof ResizeObserver === "undefined") {
      window.addEventListener("resize", update);
      return () => window.removeEventListener("resize", update);
    }
    const observer = new ResizeObserver(update);
    observer.observe(el);
    return () => observer.disconnect();
  }, [fullPage, layout.lanes.length]);

  const visibleCount = layout.lanes.reduce((sum, lane) => sum + lane.nodes.length, 0);
  const stageW = layout.width * fitScale;
  const stageH = layout.height * fitScale;
  const focusedEvent = focusedNode?.event ?? null;
  const focusedAction = focusedEvent ? eventAction(focusedEvent.payload) : "";
  const focusedDetail = focusedEvent ? eventDetail(focusedEvent.payload) : "";
  const focusedTitle = focusedEvent
    ? focusedEvent.tool_name || focusedAction || focusedDetail || focusedEvent.type
    : "";
  const focusedFacts = focusedEvent ? eventFacts(focusedEvent, lang) : [];
  const detailStyle =
    focusedNode && focusedEvent
      ? (() => {
          const anchorX = (focusedNode.x + focusedNode.width / 2) * fitScale;
          const left = Math.min(Math.max(anchorX, 150), Math.max(150, stageW - 150));
          const topEdge = focusedNode.y * fitScale;
          return topEdge > 230
            ? { left, bottom: stageH - topEdge + 10 }
            : { left, top: (focusedNode.y + focusedNode.height) * fitScale + 10 };
        })()
      : undefined;

  return (
    <div className={`event-graph-box live-workflow-box ${fullPage ? "full-page" : ""}`}>
      <div className="live-workflow-head">
        <div>
          <div className="live-workflow-title">
            <span className="live-pulse" aria-hidden="true" />
            <span className="section-title">{t("logs_live_workflow")}</span>
            <span className="live-badge">{t("logs_live_badge")}</span>
          </div>
          <div className="muted small">{t("logs_live_workflow_hint")}</div>
        </div>
        <div className="live-workflow-actions">
          <span className="muted small">
            {t("logs_live_workflows_count", {
              lanes: formatNumber(layout.lanes.length, lang),
              events: formatNumber(visibleCount, lang),
            })}
          </span>
          {!fullPage ? (
            <Link className="btn btn-ghost btn-sm" to={fullPageHref}>
              {t("logs_live_full_page")}
            </Link>
          ) : null}
        </div>
      </div>
      {layout.lanes.length === 0 ? (
        <div className="live-workflow-empty">
          <span className="live-pulse live-pulse-idle" aria-hidden="true" />
          <span>{t("logs_live_empty")}</span>
        </div>
      ) : (
        <div className="live-workflow">
          <div className="live-lane-labels">
            <div
              className="live-lane-labels-inner"
              style={fullPage ? { height: layout.height * fitScale } : undefined}
            >
              {groups.map((group, index) => {
                const lane = layout.lanes[index];
                const lastEvent = lane.events[lane.events.length - 1];
                const name = group.contactName || group.key.slice(0, 8);
                return (
                  <div
                    className="live-lane-label"
                    key={lane.key}
                    style={{ height: lane.height * fitScale }}
                    title={lane.key}
                  >
                    <span className="live-lane-name">{name}</span>
                    <span
                      className={`live-lane-meta${group.waitingForUser ? " live-lane-waiting" : ""}`}
                    >
                      {lane.processing
                        ? t("run_status_processing")
                        : group.waitingForUser
                          ? t("logs_live_waiting_user")
                          : `${formatNumber(lane.nodes.length, lang)} · ${formatClock(lastEvent?.created_at ?? "", lang)}`}
                    </span>
                  </div>
                );
              })}
            </div>
          </div>
          <div className="event-canvas live-canvas" dir="ltr" ref={scrollRef}>
            <div
              className="event-scale-stage"
              style={
                fullPage
                  ? { width: layout.width * fitScale, height: layout.height * fitScale }
                  : undefined
              }
            >
            <div
              className="event-canvas-inner"
              style={{
                width: layout.width,
                height: layout.height,
                transform: fullPage ? `scale(${fitScale})` : undefined,
                transformOrigin: fullPage ? "top left" : undefined,
              }}
            >
              <GraphEdges lanes={layout.lanes} width={layout.width} height={layout.height} lang={lang} />
              {layout.lanes.flatMap((lane) => {
                const items = lane.nodes.map((node, idx) => (
                  <EventNodeCard
                    key={node.event.id}
                    event={node.event}
                    index={idx}
                    x={node.x}
                    y={node.y}
                    width={node.width}
                    height={node.height}
                    inPort={idx > 0}
                    outPort={
                      idx < lane.nodes.length - 1 ||
                      Boolean(lane.processingSlot) ||
                      Boolean(lane.waitingSlot)
                    }
                    active={focusedId === node.event.id}
                    onDetailShow={() => setFocusedId(node.event.id)}
                    onDetailHide={() =>
                      setFocusedId((cur) => (cur === node.event.id ? null : cur))
                    }
                  />
                ));
                if (lane.processingSlot) {
                  const slot = lane.processingSlot;
                  items.push(
                    <div
                      key={`processing-${lane.key}`}
                      className="event-node event-node-amber event-node-processing"
                      style={{
                        left: slot.x,
                        top: slot.y,
                        width: slot.width,
                        height: slot.height,
                      }}
                      title={lane.key}
                    >
                      {lane.nodes.length > 0 ? (
                        <span className="event-port event-port-in" aria-hidden="true" />
                      ) : null}
                      <span className="event-node-icon" aria-hidden="true">
                        <svg
                          className="live-spin"
                          viewBox="0 0 24 24"
                          width="18"
                          height="18"
                          fill="none"
                          stroke="currentColor"
                          strokeWidth="2"
                          strokeLinecap="round"
                        >
                          <path d="M12 3a9 9 0 109 9" />
                        </svg>
                      </span>
                      <div className="event-node-body">
                        <div className="event-node-title">{t("run_status_processing")}</div>
                        <div className="event-node-meta">
                          <span>{formatClock(lane.startedAt ?? "", lang)}</span>
                          <span className="event-node-step">#{formatNumber(lane.nodes.length + 1, lang)}</span>
                        </div>
                      </div>
                    </div>,
                  );
                }
                if (lane.waitingSlot) {
                  const slot = lane.waitingSlot;
                  const lastEvent = lane.events[lane.events.length - 1];
                  items.push(
                    <div
                      key={`waiting-${lane.key}`}
                      className="event-node event-node-blue event-node-processing event-node-waiting"
                      style={{
                        left: slot.x,
                        top: slot.y,
                        width: slot.width,
                        height: slot.height,
                      }}
                      title={lane.key}
                    >
                      {lane.nodes.length > 0 ? (
                        <span className="event-port event-port-in" aria-hidden="true" />
                      ) : null}
                      <span className="event-node-icon" aria-hidden="true">
                        <svg
                          viewBox="0 0 24 24"
                          width="18"
                          height="18"
                          fill="none"
                          stroke="currentColor"
                          strokeWidth="2"
                          strokeLinecap="round"
                          strokeLinejoin="round"
                        >
                          <circle cx="12" cy="12" r="9" />
                          <path d="M12 7v5l3 2" />
                        </svg>
                      </span>
                      <div className="event-node-body">
                        <div className="event-node-title">{t("logs_live_waiting_user")}</div>
                        <div className="event-node-meta">
                          <span>{formatClock(lastEvent?.created_at ?? lane.startedAt ?? "", lang)}</span>
                          <span className="event-node-step">#{formatNumber(lane.nodes.length + 1, lang)}</span>
                        </div>
                      </div>
                    </div>,
                  );
                }
                return items;
              })}
            </div>
            {focusedNode && focusedEvent ? (
              <div className="event-detail-pop" role="tooltip" style={detailStyle}>
                <div className="event-detail-head">
                  <span
                    className={`event-detail-dot event-node-${eventTone(focusedEvent.type)}`}
                    aria-hidden="true"
                  />
                  <strong className="event-detail-title">{focusedTitle}</strong>
                  <span className="event-detail-type">{focusedEvent.type}</span>
                </div>
                {focusedEvent.tool_name ? (
                  <div className="event-detail-row">
                    <span>{t("log_tool")}</span>
                    <span dir="ltr">{focusedEvent.tool_name}</span>
                  </div>
                ) : null}
                {focusedFacts.length > 0 ? (
                  focusedFacts.map((fact, index) => (
                    <div className="event-detail-row" key={`${fact.label}-${index}`}>
                      <span>{t(fact.label)}</span>
                      <span dir={fact.ltr ? "ltr" : undefined}>{fact.value}</span>
                    </div>
                  ))
                ) : (
                  <div className="event-detail-row">
                    <span>{t("log_payload")}</span>
                    <span className="muted">{t("log_no_payload")}</span>
                  </div>
                )}
                <div className="event-detail-row">
                  <span>{t("log_time")}</span>
                  <span>{formatDateTime(focusedEvent.created_at, lang)}</span>
                </div>
              </div>
            ) : null}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
