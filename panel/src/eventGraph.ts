import { formatNumber, formatPercent, formatToman, toPersianDigits } from "./format";
import type { Lang } from "./i18n";
import type { AgentEvent } from "./types";
import type { BadgeTone } from "./ui";

export const EVENT_TONE: Record<string, BadgeTone> = {
  guard_violation: "red",
  agent_error: "red",
  stt_error: "red",
  tool_rate_limited: "red",
  auto_handoff: "amber",
  handoff: "amber",
  tool_call: "blue",
  agent_reply: "green",
  payment_paid: "green",
  order_placed: "green",
  appointment_booked: "green",
  discount_approved: "violet",
  discount_auto_approved: "violet",
  discount_requested: "violet",
  discount_rejected: "red",
};

export const EVENT_NODE_WIDTH = 190;
export const EVENT_NODE_HEIGHT = 82;
export const EVENT_NODE_GAP = 92;
export const EVENT_GRAPH_PADDING_X = 28;
export const EVENT_GRAPH_PADDING_Y = 30;
export const EVENT_LANE_HEIGHT = EVENT_NODE_HEIGHT + 28;
/** Gaps used when full-page live lanes wrap into multiple serpentine rows. */
export const LIVE_WRAP_GAP_X = 64;
export const LIVE_WRAP_GAP_Y = 48;
export const LIVE_WRAP_PADDING_Y = 22;
export const LIVE_FIT_MAX_SCALE = 1.2;
export const LIVE_MAX_LANES = 6;
export const LIVE_LANE_MAX_EVENTS = 12;
export const LIVE_FULL_MAX_LANES = 12;
export const LIVE_FULL_LANE_MAX_EVENTS = 20;
/** After the agent replies, wait this long for the customer before ending the workflow. */
export const LIVE_WAIT_REPLY_MS = 30 * 1000;
/** A finished conversation stays "active" while waiting for the customer's reply. */
export const LIVE_ACTIVE_WINDOW_MS = LIVE_WAIT_REPLY_MS;
/** A later customer message starts a fresh live workflow instead of chaining. */
export const LIVE_SESSION_GAP_MS = LIVE_WAIT_REPLY_MS;

export interface EventGraphNodeLayout {
  event: AgentEvent;
  index: number;
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface EventGraphLayout {
  nodes: EventGraphNodeLayout[];
  width: number;
  height: number;
}

/** Single-row left-to-right workflow canvas layout with room for edge labels. */
export function layoutEventGraph(events: AgentEvent[]): EventGraphLayout {
  const nodes = events.map((event, index) => ({
    event,
    index,
    x: EVENT_GRAPH_PADDING_X + index * (EVENT_NODE_WIDTH + EVENT_NODE_GAP),
    y: EVENT_GRAPH_PADDING_Y,
    width: EVENT_NODE_WIDTH,
    height: EVENT_NODE_HEIGHT,
  }));
  if (nodes.length === 0) return { nodes, width: 0, height: 0 };
  const width =
    EVENT_GRAPH_PADDING_X * 2 +
    nodes.length * EVENT_NODE_WIDTH +
    (nodes.length - 1) * EVENT_NODE_GAP;
  const height = EVENT_GRAPH_PADDING_Y * 2 + EVENT_NODE_HEIGHT;
  return { nodes, width, height };
}

export interface LiveWorkflowGroup {
  key: string;
  contactName: string;
  events: AgentEvent[];
  lastId: number;
  processing: boolean;
  /** Agent replied and the workflow is waiting for the customer's answer. */
  waitingForUser: boolean;
  startedAt: string;
}

export interface LiveRunRef {
  id: string;
  conversation_id: string;
  status: string;
  contact_name?: string;
  started_at: string;
}

export interface LiveWorkflowOptions {
  now?: number;
  activeWindowMs?: number;
  sessionGapMs?: number;
  maxLanes?: number;
  maxEventsPerLane?: number;
  runs?: LiveRunRef[];
}

/**
 * Group live events into per-conversation workflows for the current process only.
 * A conversation is active while it has a `processing` run or its latest event
 * falls inside the freshness window. All runs of an active conversation chain
 * into one workflow (continuation across follow-up messages), capped to the
 * most recent events. Lanes are ordered newest first and capped.
 */
export function groupLiveWorkflows(
  events: AgentEvent[],
  opts: LiveWorkflowOptions = {},
): LiveWorkflowGroup[] {
  const maxLanes = opts.maxLanes ?? LIVE_MAX_LANES;
  const maxEvents = opts.maxEventsPerLane ?? LIVE_LANE_MAX_EVENTS;
  const nowMs = opts.now ?? Date.now();
  const windowMs = opts.activeWindowMs ?? LIVE_ACTIVE_WINDOW_MS;
  const sessionGapMs = opts.sessionGapMs ?? LIVE_SESSION_GAP_MS;

  const sorted = events.slice().sort((a, b) => a.id - b.id);
  const eventsByConv = new Map<string, AgentEvent[]>();
  for (const ev of sorted) {
    const key = ev.conversation_id || "";
    if (!key) continue;
    const list = eventsByConv.get(key);
    if (list) list.push(ev);
    else eventsByConv.set(key, [ev]);
  }

  const processingRuns = new Map<string, LiveRunRef>();
  for (const run of opts.runs ?? []) {
    if (run.status !== "processing" || !run.conversation_id) continue;
    const existing = processingRuns.get(run.conversation_id);
    if (
      !existing ||
      new Date(run.started_at).getTime() > new Date(existing.started_at).getTime()
    ) {
      processingRuns.set(run.conversation_id, run);
    }
  }

  const activeConvs = new Set<string>(processingRuns.keys());
  for (const [conv, list] of eventsByConv) {
    const latest = list[list.length - 1];
    const t = new Date(latest.created_at).getTime();
    if (!Number.isNaN(t) && nowMs - t <= windowMs) activeConvs.add(conv);
  }

  const runStarts = new Map<string, number>();
  for (const run of opts.runs ?? []) {
    if (!run.id || !run.started_at) continue;
    const t = new Date(run.started_at).getTime();
    if (!Number.isNaN(t)) runStarts.set(run.id, t);
  }

  const groups: { group: LiveWorkflowGroup; activity: number }[] = [];
  for (const conv of activeConvs) {
    const list = eventsByConv.get(conv) ?? [];
    const processingRun = processingRuns.get(conv);
    // Keep the current run's events, and chain earlier runs only when the
    // customer replied before the waiting workflow ended (within the window).
    // A later message starts a fresh workflow and hides old history.
    let sessionEvents: AgentEvent[] = [];
    if (list.length > 0 || processingRun) {
      const segments: { runId: string; events: AgentEvent[] }[] = [];
      for (const ev of list) {
        const runId = ev.run_id || "";
        const lastSeg = segments[segments.length - 1];
        if (lastSeg && runId && lastSeg.runId === runId) lastSeg.events.push(ev);
        else if (!runId && lastSeg && !lastSeg.runId) lastSeg.events.push(ev);
        else segments.push({ runId, events: [ev] });
      }
      const procStartMs = processingRun ? new Date(processingRun.started_at).getTime() : Number.NaN;
      if (processingRun && (segments.length === 0 || segments[segments.length - 1].runId !== processingRun.id)) {
        segments.push({ runId: processingRun.id, events: [] });
      }
      const segmentStartMs = (segment: { runId: string; events: AgentEvent[] }, isLast: boolean): number => {
        if (isLast && processingRun && segment.runId === processingRun.id && !Number.isNaN(procStartMs)) {
          return procStartMs;
        }
        const known = runStarts.get(segment.runId);
        if (known !== undefined) return known;
        const firstMs = new Date(segment.events[0]?.created_at ?? "").getTime();
        return Number.isNaN(firstMs) ? 0 : firstMs;
      };
      let keepFrom = segments.length - 1;
      if (keepFrom >= 0) {
        let nextStartMs = segmentStartMs(segments[keepFrom], true);
        for (let i = segments.length - 2; i >= 0; i -= 1) {
          const prevEvents = segments[i].events;
          const lastMs = new Date(prevEvents[prevEvents.length - 1]?.created_at ?? "").getTime();
          if (Number.isNaN(lastMs)) break;
          if (nextStartMs - lastMs > sessionGapMs) break;
          keepFrom = i;
          nextStartMs = segmentStartMs(segments[i], false);
        }
        sessionEvents = segments.slice(keepFrom).flatMap((segment) => segment.events);
      }
    }
    const capped = sessionEvents.slice(-maxEvents);
    const lastEvent = capped[capped.length - 1];
    const startedAt =
      processingRun?.started_at ?? capped[0]?.created_at ?? lastEvent?.created_at ?? "";
    const activity = processingRun
      ? new Date(processingRun.started_at).getTime()
      : new Date(lastEvent?.created_at ?? "").getTime();
    groups.push({
      group: {
        key: conv,
        contactName:
          processingRun?.contact_name ||
          [...capped].reverse().find((ev) => ev.contact_name)?.contact_name ||
          "",
        events: capped,
        lastId: lastEvent?.id ?? 0,
        processing: Boolean(processingRun),
        waitingForUser: !processingRun && lastEvent?.type === "agent_reply",
        startedAt,
      },
      activity: Number.isNaN(activity) ? 0 : activity,
    });
  }

  return groups
    .sort((a, b) => b.activity - a.activity || b.group.lastId - a.group.lastId || a.group.key.localeCompare(b.group.key))
    .slice(0, maxLanes)
    .map((item) => item.group);
}

export interface LiveEventGraphLane {
  key: string;
  events: AgentEvent[];
  nodes: EventGraphNodeLayout[];
  y: number;
  height: number;
  processing?: boolean;
  startedAt?: string;
  /** Appended slot for the live "processing" node when a run is in progress. */
  processingSlot?: {
    x: number;
    y: number;
    width: number;
    height: number;
  };
  /** Appended slot for the "waiting for customer reply" node after agent_reply. */
  waitingSlot?: {
    x: number;
    y: number;
    width: number;
    height: number;
  };
}

export interface LiveEventGraphLayout {
  lanes: LiveEventGraphLane[];
  width: number;
  height: number;
}

/**
 * Lay out each live workflow as a horizontal lane inside one shared canvas.
 * Without `columns` lanes stay single-row (scrollable). With `columns` each
 * lane wraps into serpentine rows of that width so nodes keep a readable size
 * inside a fixed viewport.
 */
export function layoutLiveEventGraph(
  groups: Array<
    Pick<LiveWorkflowGroup, "key" | "events"> &
      Partial<Pick<LiveWorkflowGroup, "processing" | "waitingForUser" | "startedAt">>
  >,
  opts: { columns?: number } = {},
): LiveEventGraphLayout {
  const requestedColumns = opts.columns && opts.columns > 0 ? Math.floor(opts.columns) : 0;
  const wrapped = requestedColumns > 0;
  const lanes: LiveEventGraphLane[] = [];
  let width = 0;
  let y = 0;
  for (const group of groups) {
    const hasProcessing = Boolean(group.processing);
    const hasWaiting = !hasProcessing && Boolean(group.waitingForUser);
    const total = group.events.length + (hasProcessing || hasWaiting ? 1 : 0);
    const cols = wrapped ? Math.max(1, Math.min(requestedColumns, Math.max(1, total))) : Math.max(1, total);
    const gapX = wrapped ? LIVE_WRAP_GAP_X : EVENT_NODE_GAP;
    const rows = wrapped ? Math.ceil(total / cols) : 1;
    const laneHeight = wrapped
      ? LIVE_WRAP_PADDING_Y * 2 + rows * EVENT_NODE_HEIGHT + (rows - 1) * LIVE_WRAP_GAP_Y
      : EVENT_LANE_HEIGHT;
    const topPad = wrapped ? LIVE_WRAP_PADDING_Y : 14;
    const slot = (index: number) => {
      if (!wrapped) {
        return {
          x: EVENT_GRAPH_PADDING_X + index * (EVENT_NODE_WIDTH + EVENT_NODE_GAP),
          y: y + topPad,
        };
      }
      const row = Math.floor(index / cols);
      const col = index % cols;
      const slotCol = row % 2 === 0 ? col : cols - 1 - col;
      return {
        x: EVENT_GRAPH_PADDING_X + slotCol * (EVENT_NODE_WIDTH + gapX),
        y: y + topPad + row * (EVENT_NODE_HEIGHT + LIVE_WRAP_GAP_Y),
      };
    };
    const nodes = group.events.map((event, index) => {
      const pos = slot(index);
      return {
        event,
        index,
        x: pos.x,
        y: pos.y,
        width: EVENT_NODE_WIDTH,
        height: EVENT_NODE_HEIGHT,
      };
    });
    const processingPos = hasProcessing ? slot(nodes.length) : null;
    const processingSlot = processingPos
      ? {
          x: processingPos.x,
          y: processingPos.y,
          width: EVENT_NODE_WIDTH,
          height: EVENT_NODE_HEIGHT,
        }
      : undefined;
    const waitingPos = hasWaiting ? slot(nodes.length) : null;
    const waitingSlot = waitingPos
      ? {
          x: waitingPos.x,
          y: waitingPos.y,
          width: EVENT_NODE_WIDTH,
          height: EVENT_NODE_HEIGHT,
        }
      : undefined;
    const totalSlots = nodes.length + (processingSlot ? 1 : 0) + (waitingSlot ? 1 : 0);
    if (totalSlots > 0) {
      const laneWidth = wrapped
        ? EVENT_GRAPH_PADDING_X * 2 +
          cols * EVENT_NODE_WIDTH +
          (cols - 1) * gapX
        : EVENT_GRAPH_PADDING_X * 2 +
          totalSlots * EVENT_NODE_WIDTH +
          (totalSlots - 1) * EVENT_NODE_GAP;
      width = Math.max(width, laneWidth);
    }
    lanes.push({
      key: group.key,
      events: group.events,
      nodes,
      y,
      height: laneHeight,
      processing: group.processing,
      startedAt: group.startedAt,
      processingSlot,
      waitingSlot,
    });
    y += laneHeight;
  }
  return { lanes, width: Math.max(width, 260), height: y };
}

export interface FittedLiveEventGraph {
  layout: LiveEventGraphLayout;
  scale: number;
  columns: number;
}

/**
 * Choose the serpentine column count that maximizes readable node scale inside
 * a viewport, wrapping chains instead of shrinking them into a thin strip.
 */
export function fitLiveEventGraph(
  groups: Parameters<typeof layoutLiveEventGraph>[0],
  viewportWidth: number,
  viewportHeight: number,
  maxScale = LIVE_FIT_MAX_SCALE,
): FittedLiveEventGraph {
  if (viewportWidth <= 0 || viewportHeight <= 0) {
    return { layout: layoutLiveEventGraph(groups), scale: 1, columns: 0 };
  }
  const maxSlots = groups.reduce(
    (max, group) =>
      Math.max(
        max,
        group.events.length +
          (group.processing || (!group.processing && group.waitingForUser) ? 1 : 0),
      ),
    0,
  );
  if (maxSlots === 0) {
    return { layout: layoutLiveEventGraph(groups), scale: 1, columns: 0 };
  }
  let best: FittedLiveEventGraph | null = null;
  let bestScore = -1;
  for (let columns = 1; columns <= maxSlots; columns += 1) {
    const layout = layoutLiveEventGraph(groups, { columns });
    if (layout.width <= 0 || layout.height <= 0) continue;
    const rawScale = Math.min(viewportWidth / layout.width, viewportHeight / layout.height);
    const scale = Math.min(maxScale, rawScale);
    const better =
      !best ||
      scale > bestScore + 1e-6 ||
      (Math.abs(scale - bestScore) <= 1e-6 &&
        (layout.height < best.layout.height ||
          (layout.height === best.layout.height && layout.width < best.layout.width)));
    if (better) {
      best = { layout, scale, columns };
      bestScore = scale;
    }
  }
  return best ?? { layout: layoutLiveEventGraph(groups), scale: 1, columns: 0 };
}

export function eventTone(type: string): BadgeTone {
  return EVENT_TONE[type] ?? "gray";
}

export interface EventTypeCount {
  type: string;
  count: number;
  share: number;
}

/** Count events by type, sorted by frequency then type name. */
export function countEventTypes(events: Pick<AgentEvent, "type">[]): EventTypeCount[] {
  const counts = new Map<string, number>();
  for (const ev of events) {
    const type = ev.type || "unknown";
    counts.set(type, (counts.get(type) ?? 0) + 1);
  }
  const total = events.length;
  return Array.from(counts.entries())
    .map(([type, count]) => ({ type, count, share: total > 0 ? count / total : 0 }))
    .sort((a, b) => b.count - a.count || a.type.localeCompare(b.type));
}

/** Milliseconds between two events, clamped at zero; null if either timestamp is invalid. */
export function eventGapMs(
  prev: Pick<AgentEvent, "created_at"> | null | undefined,
  curr: Pick<AgentEvent, "created_at">,
): number | null {
  if (!prev) return null;
  const a = new Date(prev.created_at).getTime();
  const b = new Date(curr.created_at).getTime();
  if (Number.isNaN(a) || Number.isNaN(b)) return null;
  return Math.max(0, b - a);
}

/** Extract a decision action from a raw event payload. */
export function eventAction(payload: unknown): string {
  if (!payload || typeof payload !== "object" || Array.isArray(payload)) return "";
  const action = (payload as Record<string, unknown>).action;
  return typeof action === "string" ? action : "";
}

/** Extract the human-readable detail from a raw event payload. */
export function eventDetail(payload: unknown): string {
  if (!payload || typeof payload !== "object" || Array.isArray(payload)) return "";
  const detail = (payload as Record<string, unknown>).detail;
  return typeof detail === "string" ? detail : "";
}

export interface EventFact {
  /** i18n key for the row label. */
  label: string;
  value: string;
  ltr?: boolean;
}

type JsonRecord = Record<string, unknown>;

function recordOf(value: unknown): JsonRecord {
  if (typeof value === "string") {
    const trimmed = value.trim();
    if (!trimmed.startsWith("{")) return {};
    try {
      return recordOf(JSON.parse(trimmed));
    } catch {
      return {};
    }
  }
  if (value && typeof value === "object" && !Array.isArray(value)) return value as JsonRecord;
  return {};
}

function textOf(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

function numberOf(value: unknown): number | null {
  if (typeof value === "number" && Number.isFinite(value)) return value;
  if (typeof value === "string" && value.trim() !== "") {
    const parsed = Number(value);
    if (Number.isFinite(parsed)) return parsed;
  }
  return null;
}

function joinList(parts: string[], lang: Lang): string {
  return parts.filter(Boolean).join(lang === "fa" ? "، " : ", ");
}

/**
 * Human-readable important facts for an event detail popover. Curates payload
 * fields (reply text, products, items, totals, customer info, ...) instead of
 * exposing raw JSON.
 */
export function eventFacts(ev: AgentEvent, lang: Lang): EventFact[] {
  const facts: EventFact[] = [];
  const add = (label: string, value: string, opts: { ltr?: boolean } = {}) => {
    const text = value.trim();
    if (!text) return;
    if (facts.some((fact) => fact.label === label && fact.value === text)) return;
    facts.push({ label, value: text, ...opts });
  };

  const payload = recordOf(ev.payload);
  const result = recordOf(payload.result);
  const data = recordOf(payload.data);
  const directArgs = recordOf(payload.arguments);
  const effectiveArgs =
    Object.keys(directArgs).length > 0
      ? directArgs
      : Object.keys(recordOf(result.arguments)).length > 0
        ? recordOf(result.arguments)
        : recordOf(data.arguments);
  const cart = recordOf(result.cart);
  const order = recordOf(result.order);
  const delivery = recordOf(result.delivery);

  if (ev.type === "agent_reply") {
    add("logs_event_reply", textOf(payload.reply));
  } else if (ev.type === "handoff") {
    add("logs_event_reason", textOf(payload.reason));
    add("handoff_summary", textOf(payload.summary));
  } else if (ev.type === "guard_violation") {
    add("logs_event_rule", textOf(payload.rule));
  } else if (ev.type === "order_placed") {
    const total = numberOf(payload.total_toman);
    if (total !== null) add("order_total", formatToman(total, lang));
    const pct = numberOf(payload.discount_percent);
    if (pct !== null && pct > 0) add("logs_event_discount", formatPercent(pct, lang));
  } else if (ev.type === "payment_link_created") {
    const amount = numberOf(payload.amount_toman);
    if (amount !== null) add("logs_event_amount", formatToman(amount, lang));
  } else if (
    ev.type === "discount_requested" ||
    ev.type === "discount_approved" ||
    ev.type === "discount_rejected" ||
    ev.type === "discount_auto_approved"
  ) {
    const pct = numberOf(payload.percent);
    if (pct !== null) add("logs_event_discount", formatPercent(pct, lang));
  } else if (ev.type === "agent_error" || ev.type === "stt_error") {
    add("logs_event_message", textOf(payload.error) || textOf(payload.message));
  }

  if (ev.type === "tool_call" || ev.type === "decision") {
    const query = textOf(effectiveArgs.query) || textOf(result.query);
    add("logs_event_query", query);

    const productName = textOf(result.name);
    if (productName) {
      const qty = numberOf(result.quantity_added) ?? numberOf(effectiveArgs.quantity);
      const suffix = qty !== null && qty > 1 ? ` × ${formatNumber(qty, lang)}` : "";
      add("logs_event_product", `${productName}${suffix}`);
      const price = textOf(result.price_label);
      if (price) add("logs_event_amount", price);
      const stock = numberOf(result.stock);
      if (stock !== null) add("logs_event_stock", formatNumber(stock, lang));
    }

    const itemListValue = productName
      ? result.items
      : result.items ?? order.items ?? cart.items;
    const itemList = Array.isArray(itemListValue) ? itemListValue : [];
    if (itemList.length > 0) {
      const parts: string[] = [];
      for (const raw of itemList.slice(0, 6)) {
        const item = recordOf(raw);
        const name = textOf(item.name) || textOf(item.title);
        if (!name) continue;
        const qty = numberOf(item.quantity);
        const price = textOf(item.price_label) || textOf(item.unit_price_label);
        let line = qty !== null && qty > 1 ? `${formatNumber(qty, lang)} × ${name}` : name;
        if (price) line += ` — ${price}`;
        parts.push(line);
      }
      if (itemList.length > 6) parts.push("…");
      add("logs_event_items", joinList(parts, lang));
    }

    const totalLabel =
      textOf(result.total_label) || textOf(cart.total_label) || textOf(order.total_label);
    if (totalLabel) add("order_total", totalLabel);

    const customer =
      textOf(delivery.recipient_name) ||
      textOf(order.recipient_name) ||
      textOf(result.recipient_name);
    add("logs_event_customer", customer);

    const phone = textOf(delivery.phone) || textOf(order.recipient_phone);
    add("order_phone", phone, { ltr: true });

    const city = textOf(delivery.city) || textOf(order.shipping_city);
    add("logs_event_city", city);

    const address = textOf(delivery.address) || textOf(order.shipping_address);
    add("order_address", address);

    const amountLabel = textOf(result.amount_label);
    if (amountLabel) add("logs_event_amount", amountLabel);

    const message = textOf(result.message);
    if (message && !/^(ok|success)$/i.test(message)) {
      add("logs_event_message", message);
    }

    add("handoff_summary", textOf(result.summary) || textOf(effectiveArgs.summary));
    add("logs_event_reason", textOf(effectiveArgs.reason));

    const pct = numberOf(result.discount_percent) ?? numberOf(effectiveArgs.discount_percent);
    if (pct !== null && pct > 0) add("logs_event_discount", formatPercent(pct, lang));

    if (payload.ok === false) {
      add("logs_event_message", textOf(payload.error));
    }
  }

  if (facts.length === 0) {
    add("logs_event_message", textOf(payload.message));
    add("logs_event_reason", textOf(payload.reason));
    add("handoff_summary", textOf(payload.summary));
    add("logs_event_reply", textOf(payload.reply));
  }
  return facts;
}

export function formatGap(ms: number, lang: Lang): string {
  let text: string;
  if (ms < 1000) text = `${Math.round(ms)}ms`;
  else if (ms < 60_000) text = `${(ms / 1000).toFixed(ms < 10_000 ? 1 : 0)}s`;
  else text = `${Math.round(ms / 60_000)}m`;
  return lang === "fa" ? toPersianDigits(text) : text;
}

export function formatClock(iso: string, lang: Lang): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "\u2014";
  try {
    return new Intl.DateTimeFormat(lang === "fa" ? "fa-IR" : "en-GB", {
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
      hour12: false,
    }).format(date);
  } catch {
    return date.toISOString().slice(11, 19);
  }
}
