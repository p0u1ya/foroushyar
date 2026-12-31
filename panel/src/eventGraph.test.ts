import { describe, expect, it } from "vitest";
import {
  countEventTypes,
  eventAction,
  eventDetail,
  eventFacts,
  eventGapMs,
  eventTone,
  fitLiveEventGraph,
  formatGap,
  groupLiveWorkflows,
  layoutEventGraph,
  layoutLiveEventGraph,
} from "./eventGraph";

describe("eventGraph helpers", () => {
  it("counts event types sorted by frequency then name", () => {
    const rows = countEventTypes([
      { type: "tool_call" },
      { type: "decision" },
      { type: "tool_call" },
      { type: "agent_reply" },
    ]);
    expect(rows).toEqual([
      { type: "tool_call", count: 2, share: 0.5 },
      { type: "agent_reply", count: 1, share: 0.25 },
      { type: "decision", count: 1, share: 0.25 },
    ]);
  });

  it("returns no rows for an empty event list", () => {
    expect(countEventTypes([])).toEqual([]);
  });

  it("computes non-negative gaps between ordered events", () => {
    const prev = { created_at: "2026-01-01T10:00:00.000Z" };
    expect(eventGapMs(prev, { created_at: "2026-01-01T10:00:01.500Z" })).toBe(1500);
    expect(eventGapMs(prev, { created_at: "2026-01-01T09:59:59.000Z" })).toBe(0);
    expect(eventGapMs(null, prev)).toBeNull();
    expect(eventGapMs(prev, { created_at: "not-a-date" })).toBeNull();
  });

  it("formats gaps for both languages", () => {
    expect(formatGap(12, "en")).toBe("12ms");
    expect(formatGap(1500, "en")).toBe("1.5s");
    expect(formatGap(65_000, "en")).toBe("1m");
    expect(formatGap(1500, "fa")).toBe("۱.۵s");
  });

  it("maps event types to badge tones with a gray fallback", () => {
    expect(eventTone("guard_violation")).toBe("red");
    expect(eventTone("tool_call")).toBe("blue");
    expect(eventTone("agent_reply")).toBe("green");
    expect(eventTone("unknown_event")).toBe("gray");
  });

  it("extracts a string action and detail from object payloads only", () => {
    expect(eventAction({ action: "tool_call" })).toBe("tool_call");
    expect(eventAction({ action: 3 })).toBe("");
    expect(eventAction("raw")).toBe("");
    expect(eventAction(null)).toBe("");
    expect(eventAction([])).toBe("");
    expect(eventDetail({ detail: "search_catalog" })).toBe("search_catalog");
    expect(eventDetail({ detail: 9 })).toBe("");
    expect(eventDetail(null)).toBe("");
  });

  it("extracts curated important event facts instead of raw JSON", () => {
    const ev = (type: string, tool_name: string, payload: unknown) => ({
      id: 1,
      type,
      tool_name,
      payload,
      created_at: "2026-01-01T10:00:00Z",
    });
    expect(eventFacts(ev("agent_reply", "", { reply: "سلام", provider: "x", model: "m" }), "fa")).toEqual([
      { label: "logs_event_reply", value: "سلام" },
    ]);
    const search = eventFacts(
      ev("tool_call", "search_catalog", {
        ok: true,
        arguments: { query: "جردن" },
        result: { count: 1, items: [{ name: "جردن وان", price_label: "۲۰۰٬۰۰۰ تومان" }] },
      }),
      "fa",
    );
    expect(search).toContainEqual({ label: "logs_event_query", value: "جردن" });
    expect(search).toContainEqual({
      label: "logs_event_items",
      value: "جردن وان — ۲۰۰٬۰۰۰ تومان",
    });
    expect(search.some((fact) => fact.value.includes("{"))).toBe(false);
    expect(
      eventFacts(ev("order_placed", "", { total_toman: 400000, discount_percent: 10, order_id: "o1" }), "en"),
    ).toEqual([
      { label: "order_total", value: "400,000 Toman" },
      { label: "logs_event_discount", value: "10%" },
    ]);
  });

  it("lays out events left-to-right in logical order with edge gaps", () => {
    const events = [
      { id: 1, type: "decision", tool_name: "", payload: null, created_at: "2026-01-01T10:00:00Z" },
      { id: 2, type: "tool_call", tool_name: "search_catalog", payload: null, created_at: "2026-01-01T10:00:01Z" },
      { id: 3, type: "agent_reply", tool_name: "", payload: null, created_at: "2026-01-01T10:00:02Z" },
    ];
    const layout = layoutEventGraph(events);
    expect(layout.nodes).toHaveLength(3);
    expect(layout.nodes[1].x - layout.nodes[0].x).toBeGreaterThan(layout.nodes[0].width);
    expect(layout.nodes[1].x).toBeGreaterThan(layout.nodes[0].x);
    expect(layout.nodes[2].x).toBeGreaterThan(layout.nodes[1].x);
    expect(layout.width).toBeGreaterThan(layout.nodes[2].x + layout.nodes[2].width);
    expect(layout.height).toBeGreaterThan(layout.nodes[0].height);
    expect(layoutEventGraph([])).toEqual({ nodes: [], width: 0, height: 0 });
  });

  it("groups live events by conversation, newest lane first, chronological nodes, capped", () => {
    const ev = (id: number, conversation_id: string, contact_name = "") => ({
      id,
      type: "tool_call",
      tool_name: "search_catalog",
      payload: null,
      created_at: `2026-01-01T10:00:0${id}Z`,
      conversation_id,
      contact_name,
    });
    const now = Date.parse("2026-01-01T10:00:10Z");
    const input = [ev(4, "c2", "Sara"), ev(1, "c1"), ev(3, "c2"), ev(2, "c1")];
    const groups = groupLiveWorkflows(input, { now, maxLanes: 1, maxEventsPerLane: 2 });
    expect(groups).toHaveLength(1);
    expect(groups[0].key).toBe("c2");
    expect(groups[0].contactName).toBe("Sara");
    expect(groups[0].events.map((e) => e.id)).toEqual([3, 4]);
    expect(groups[0].lastId).toBe(4);
    expect(groups[0].processing).toBe(false);

    const all = groupLiveWorkflows(input, { now });
    expect(all.map((g) => g.key)).toEqual(["c2", "c1"]);
    expect(all[1].events.map((e) => e.id)).toEqual([1, 2]);
  });

  it("keeps only fresh conversations and chains runs of the same conversation, excluding system history", () => {
    const now = Date.parse("2026-01-01T10:10:00Z");
    const old = {
      id: 1,
      type: "agent_reply",
      tool_name: "",
      payload: null,
      created_at: "2026-01-01T09:00:00Z",
      conversation_id: "old",
      run_id: "r-old",
    };
    const prevRun = {
      id: 2,
      type: "agent_reply",
      tool_name: "",
      payload: null,
      created_at: "2026-01-01T10:09:00Z",
      conversation_id: "c1",
      run_id: "r1",
    };
    const currRun = {
      id: 3,
      type: "tool_call",
      tool_name: "search_catalog",
      payload: null,
      created_at: "2026-01-01T10:09:30Z",
      conversation_id: "c1",
      run_id: "r2",
    };
    const system = { id: 9, type: "order_expired", tool_name: "", payload: null, created_at: "2026-01-01T10:09:50Z" };
    const input = [system, currRun, old, prevRun];
    const groups = groupLiveWorkflows(input, { now });
    expect(groups.map((g) => g.key)).toEqual(["c1"]);
    // Follow-up runs continue the same workflow instead of replacing it.
    expect(groups[0].events.map((e) => e.id)).toEqual([2, 3]);
    expect(input.map((e) => e.id)).toEqual([9, 3, 1, 2]);
  });

  it("waits 30 seconds for the customer after an agent reply, then ends the workflow", () => {
    const reply = {
      id: 1,
      type: "agent_reply",
      tool_name: "",
      payload: { reply: "سلام" },
      created_at: "2026-01-02T10:00:00Z",
      conversation_id: "c1",
      run_id: "r1",
    };
    const waitingNow = Date.parse("2026-01-02T10:00:29Z");
    const waiting = groupLiveWorkflows([reply], { now: waitingNow });
    expect(waiting).toHaveLength(1);
    expect(waiting[0].waitingForUser).toBe(true);
    expect(waiting[0].processing).toBe(false);

    const endedNow = Date.parse("2026-01-02T10:00:31Z");
    expect(groupLiveWorkflows([reply], { now: endedNow })).toEqual([]);

    // A message after the wait timeout starts a fresh workflow.
    const lateRun = groupLiveWorkflows([reply], {
      now: Date.parse("2026-01-02T10:00:45Z"),
      runs: [
        {
          id: "r2",
          conversation_id: "c1",
          status: "processing",
          contact_name: "Ali",
          started_at: "2026-01-02T10:00:40Z",
        },
      ],
    });
    expect(lateRun).toHaveLength(1);
    expect(lateRun[0].events).toEqual([]);
    expect(lateRun[0].processing).toBe(true);
    expect(lateRun[0].waitingForUser).toBe(false);
  });

  it("continues the same workflow when the customer replies inside 30 seconds", () => {
    const reply = {
      id: 1,
      type: "agent_reply",
      tool_name: "",
      payload: null,
      created_at: "2026-01-02T10:00:00Z",
      conversation_id: "c1",
      run_id: "r1",
    };
    const nextEvent = {
      id: 2,
      type: "decision",
      tool_name: "",
      payload: null,
      created_at: "2026-01-02T10:00:20Z",
      conversation_id: "c1",
      run_id: "r2",
    };
    const groups = groupLiveWorkflows([reply, nextEvent], {
      now: Date.parse("2026-01-02T10:00:25Z"),
      runs: [
        { id: "r1", conversation_id: "c1", status: "completed", started_at: "2026-01-02T09:59:55Z" },
        { id: "r2", conversation_id: "c1", status: "processing", started_at: "2026-01-02T10:00:20Z" },
      ],
    });
    expect(groups).toHaveLength(1);
    expect(groups[0].events.map((e) => e.id)).toEqual([1, 2]);
    expect(groups[0].processing).toBe(true);
    expect(groups[0].waitingForUser).toBe(false);
  });

  it("drops old conversation history when a returning user starts a new workflow", () => {
    const old1 = {
      id: 1,
      type: "decision",
      tool_name: "",
      payload: null,
      created_at: "2026-01-01T09:00:00Z",
      conversation_id: "c1",
      run_id: "old-run",
    };
    const old2 = {
      id: 2,
      type: "agent_reply",
      tool_name: "",
      payload: null,
      created_at: "2026-01-01T09:05:00Z",
      conversation_id: "c1",
      run_id: "old-run",
    };
    const fresh = {
      id: 3,
      type: "decision",
      tool_name: "",
      payload: null,
      created_at: "2026-01-02T10:00:05Z",
      conversation_id: "c1",
      run_id: "new-run",
    };
    const now = Date.parse("2026-01-02T10:00:10Z");
    const runs = [
      {
        id: "new-run",
        conversation_id: "c1",
        status: "processing",
        contact_name: "Ali",
        started_at: "2026-01-02T10:00:00Z",
      },
    ];
    const beforeStream = groupLiveWorkflows([old1, old2], { now, runs });
    expect(beforeStream).toHaveLength(1);
    expect(beforeStream[0].events).toEqual([]);
    expect(beforeStream[0].processing).toBe(true);

    const afterStream = groupLiveWorkflows([old1, old2, fresh], { now, runs });
    expect(afterStream[0].events.map((e) => e.id)).toEqual([3]);
  });

  it("shows processing runs as active lanes and keeps prior steps in the chain", () => {
    const now = Date.parse("2026-01-01T10:10:00Z");
    const events = [
      {
        id: 1,
        type: "agent_reply",
        tool_name: "",
        payload: null,
        created_at: "2026-01-01T10:09:35Z",
        conversation_id: "c1",
        run_id: "old-run",
      },
    ];
    const groups = groupLiveWorkflows(events, {
      now,
      runs: [
        {
          id: "new-run",
          conversation_id: "c1",
          status: "processing",
          contact_name: "Ali",
          started_at: "2026-01-01T10:09:55Z",
        },
        {
          id: "done-run",
          conversation_id: "c2",
          status: "completed",
          contact_name: "Sara",
          started_at: "2026-01-01T10:09:50Z",
        },
      ],
    });
    expect(groups).toHaveLength(1);
    expect(groups[0]).toMatchObject({
      key: "c1",
      contactName: "Ali",
      processing: true,
      startedAt: "2026-01-01T10:09:55Z",
    });
    expect(groups[0].events.map((e) => e.id)).toEqual([1]);
  });

  it("appends the processing slot after the last chained event node", () => {
    const a1 = { id: 1, type: "agent_reply", tool_name: "", payload: null, created_at: "2026-01-01T10:00:00Z" };
    const a2 = { id: 2, type: "decision", tool_name: "", payload: null, created_at: "2026-01-01T10:00:05Z" };
    const layout = layoutLiveEventGraph([
      { key: "c1", events: [a1, a2], processing: true, startedAt: "2026-01-01T10:00:05Z" },
    ]);
    const lane = layout.lanes[0];
    expect(lane.nodes).toHaveLength(2);
    expect(lane.processingSlot).toBeDefined();
    expect(lane.processingSlot!.x).toBeGreaterThan(lane.nodes[1].x);
    expect(lane.processingSlot!.x - lane.nodes[1].x).toBeGreaterThan(lane.nodes[1].width);
    expect(layout.width).toBeGreaterThan(lane.processingSlot!.x + lane.processingSlot!.width);
  });

  it("wraps long live chains into serpentine rows at readable scale", () => {
    const events = Array.from({ length: 20 }, (_, i) => ({
      id: i + 1,
      type: "tool_call",
      tool_name: "search_catalog",
      payload: null,
      created_at: `2026-01-01T10:00:${String(i).padStart(2, "0")}Z`,
      conversation_id: "c1",
    }));
    const groups = [{ key: "c1", events }];
    const singleRowScale = 1500 / layoutLiveEventGraph(groups).width;
    const fitted = fitLiveEventGraph(groups, 1500, 700);
    expect(fitted.columns).toBeGreaterThan(1);
    expect(fitted.columns).toBeLessThan(20);
    expect(fitted.scale).toBeGreaterThan(singleRowScale * 2);
    const lane = fitted.layout.lanes[0];
    const cols = fitted.columns;
    expect(lane.nodes[cols].y).toBeGreaterThan(lane.nodes[0].y);
    expect(lane.nodes[cols].x).toBe(lane.nodes[cols - 1].x);
    expect(lane.nodes[cols + 1].x).toBeLessThan(lane.nodes[cols].x);
  });

  it("appends a waiting-for-user slot after the agent reply node", () => {
    const a1 = { id: 1, type: "agent_reply", tool_name: "", payload: null, created_at: "2026-01-01T10:00:00Z" };
    const layout = layoutLiveEventGraph([
      { key: "c1", events: [a1], waitingForUser: true, startedAt: "2026-01-01T10:00:00Z" },
    ]);
    const lane = layout.lanes[0];
    expect(lane.processingSlot).toBeUndefined();
    expect(lane.waitingSlot).toBeDefined();
    expect(lane.waitingSlot!.x).toBeGreaterThan(lane.nodes[0].x);
    expect(lane.waitingSlot!.x - lane.nodes[0].x).toBeGreaterThan(lane.nodes[0].width);
    expect(layout.width).toBeGreaterThan(lane.waitingSlot!.x + lane.waitingSlot!.width);
  });

  it("places the processing slot on the next wrapped row when the row is full", () => {
    const events = Array.from({ length: 4 }, (_, i) => ({
      id: i + 1,
      type: "tool_call",
      tool_name: "",
      payload: null,
      created_at: "2026-01-01T10:00:00Z",
    }));
    const layout = layoutLiveEventGraph([{ key: "c1", events, processing: true }], { columns: 4 });
    const lane = layout.lanes[0];
    expect(lane.processingSlot).toBeDefined();
    expect(lane.processingSlot!.y).toBeGreaterThan(lane.nodes[0].y);
    expect(lane.processingSlot!.x).toBe(lane.nodes[3].x);
  });

  it("stacks live workflow lanes vertically with aligned node rows", () => {
    const a1 = { id: 1, type: "decision", tool_name: "", payload: null, created_at: "2026-01-01T10:00:00Z" };
    const a2 = { id: 2, type: "tool_call", tool_name: "search_catalog", payload: null, created_at: "2026-01-01T10:00:01Z" };
    const b1 = { id: 3, type: "agent_reply", tool_name: "", payload: null, created_at: "2026-01-01T10:00:02Z" };
    const layout = layoutLiveEventGraph([
      { key: "c1", events: [a1, a2] },
      { key: "c2", events: [b1] },
    ]);
    expect(layout.lanes).toHaveLength(2);
    expect(layout.lanes[1].y).toBeGreaterThan(layout.lanes[0].y);
    expect(layout.lanes[1].nodes[0].y).toBeGreaterThan(layout.lanes[0].nodes[0].y);
    expect(layout.width).toBeGreaterThan(layout.lanes[0].nodes[1].x + layout.lanes[0].nodes[1].width);
    expect(layout.height).toBe(layout.lanes[1].y + layout.lanes[1].height);
  });
});
