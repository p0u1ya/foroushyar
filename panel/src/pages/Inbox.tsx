import { useCallback, useEffect, useRef, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { api, errorMessage } from "../api";
import { useAuth } from "../auth";
import { formatDateTime, shortText, timeAgo, toPersianDigits } from "../format";
import { useDocumentTitle, usePolling } from "../hooks";
import { useI18n } from "../I18nProvider";
import { channelKey, orderStatusKey, STAGES, stageKey, STATUSES, statusKey, senderKey } from "../stages";
import type { Conversation, ConversationDetail, ConversationStatus, DiscountRequest, Stage } from "../types";
import { Badge, EmptyState, ErrorBox, Spinner, useToast, type BadgeTone } from "../ui";

const STAGE_TONE: Record<Stage, BadgeTone> = {
  new: "blue",
  negotiating: "amber",
  order_placed: "violet",
  paid: "green",
  lost: "red",
};

const RUN_TONE: Record<string, BadgeTone> = { processing: "amber", completed: "green", failed: "red" };
const ORDER_TONE: Record<string, BadgeTone> = { pending_payment: "amber", paid: "green", fulfilled: "blue", cancelled: "gray" };

export default function Inbox() {
  const { t, lang } = useI18n();
  const { isOwner } = useAuth();
  const toast = useToast();
  useDocumentTitle(t("inbox_title"));

  const [searchParams, setSearchParams] = useSearchParams();
  const selectedId = searchParams.get("c");

  const [q, setQ] = useState("");
  const [statusFilter, setStatusFilter] = useState("");
  const [stageFilter, setStageFilter] = useState("");
  const [conversations, setConversations] = useState<Conversation[]>([]);
  const [listLoaded, setListLoaded] = useState(false);
  const [listError, setListError] = useState("");

  const [detail, setDetail] = useState<ConversationDetail | null>(null);
  const [detailError, setDetailError] = useState("");
  const [detailLoading, setDetailLoading] = useState(false);
  const [reply, setReply] = useState("");
  const [sending, setSending] = useState(false);
  const [deciding, setDeciding] = useState("");
  const threadEnd = useRef<HTMLDivElement | null>(null);
  const selectedRef = useRef<string | null>(selectedId);
  selectedRef.current = selectedId;

  const loadList = useCallback(async () => {
    try {
      const res = await api.listConversations({ q: q.trim(), status: statusFilter, stage: stageFilter, limit: 80 });
      setConversations(res.conversations);
      setListError("");
    } catch (err) {
      setListError(errorMessage(err, t("unknownError")));
    } finally {
      setListLoaded(true);
    }
  }, [q, statusFilter, stageFilter, t]);

  const loadDetail = useCallback(async () => {
    const id = selectedId;
    if (!id) {
      setDetail(null);
      return;
    }
    try {
      const res = await api.getConversation(id);
      if (selectedRef.current !== id) return;
      setDetail(res);
      setDetailError("");
    } catch (err) {
      if (selectedRef.current !== id) return;
      setDetailError(errorMessage(err, t("unknownError")));
    } finally {
      if (selectedRef.current === id) setDetailLoading(false);
    }
  }, [selectedId, t]);

  usePolling(loadList, 12000);
  usePolling(loadDetail, 4000, Boolean(selectedId));

  useEffect(() => {
    if (!selectedId) return;
    setDetail(null);
    setDetailLoading(true);
    setReply("");
    setDetailError("");
  }, [selectedId]);

  useEffect(() => {
    const end = threadEnd.current;
    if (!end) return;
    const container = end.closest(".detail-body");
    if (container instanceof HTMLElement) container.scrollTop = container.scrollHeight;
  }, [detail?.messages.length, selectedId]);

  function select(id: string | null) {
    if (id) setSearchParams({ c: id });
    else setSearchParams({});
  }

  async function patchConversation(patch: { stage?: Stage; status?: ConversationStatus }) {
    if (!detail) return;
    try {
      await api.updateConversation(detail.conversation.id, patch);
      await Promise.all([loadDetail(), loadList()]);
    } catch (err) {
      toast.push(errorMessage(err, t("unknownError")), "error");
    }
  }

  async function sendReply() {
    if (!detail || !reply.trim() || sending) return;
    setSending(true);
    try {
      const res = await api.sendReply(detail.conversation.id, reply.trim());
      setReply("");
      if (res.delivery_error) toast.push(res.delivery_error, "error");
      await Promise.all([loadDetail(), loadList()]);
    } catch (err) {
      toast.push(errorMessage(err, t("msg_send_failed")), "error");
    } finally {
      setSending(false);
    }
  }

  async function decideDiscount(req: DiscountRequest, approve: boolean) {
    const percent = lang === "fa" ? toPersianDigits(req.requested_percent) : String(req.requested_percent);
    const question = approve
      ? t("approve_confirm", { percent })
      : t("reject_confirm", { percent });
    if (!window.confirm(question)) return;
    setDeciding(req.id);
    try {
      const res = approve ? await api.approveDiscount(req.id) : await api.rejectDiscount(req.id);
      if (res.delivery_warning) toast.push(res.delivery_warning, "error");
      else toast.push(t("discount_message_sent"), "ok");
      await Promise.all([loadDetail(), loadList()]);
    } catch (err) {
      toast.push(errorMessage(err, t("unknownError")), "error");
    } finally {
      setDeciding("");
    }
  }

  const conv = detail?.conversation;
  const pendingDiscounts = (detail?.discount_requests ?? []).filter((d) => d.status === "pending");
  const decidedDiscounts = (detail?.discount_requests ?? []).filter((d) => d.status !== "pending");

  return (
    <div className="page page-flush">
      <div className={`inbox ${selectedId ? "has-selection" : ""}`}>
        <aside className="inbox-list card">
          <div className="inbox-list-head">
            <h2>{t("inbox_title")}</h2>
            <div className="inbox-filters">
              <input
                className="input"
                placeholder={t("inbox_search")}
                value={q}
                onChange={(e) => setQ(e.target.value)}
              />
              <div className="filter-row">
                <select className="select" value={statusFilter} onChange={(e) => setStatusFilter(e.target.value)} aria-label={t("status_label")}>
                  <option value="">{t("status_label")}: {t("all")}</option>
                  {STATUSES.map((s) => (
                    <option key={s} value={s}>{t(statusKey(s))}</option>
                  ))}
                </select>
                <select className="select" value={stageFilter} onChange={(e) => setStageFilter(e.target.value)} aria-label={t("stage_label")}>
                  <option value="">{t("stage_label")}: {t("all")}</option>
                  {STAGES.map((s) => (
                    <option key={s} value={s}>{t(stageKey(s))}</option>
                  ))}
                </select>
              </div>
            </div>
          </div>
          <div className="conv-list">
            {listError ? <ErrorBox message={listError} onRetry={() => void loadList()} /> : null}
            {!listLoaded ? (
              <Spinner label={t("loading")} />
            ) : conversations.length === 0 ? (
              <EmptyState title={t("inbox_empty")} icon="💬" />
            ) : (
              conversations.map((c) => (
                <button
                  key={c.id}
                  type="button"
                  className={`conv-item ${c.id === selectedId ? "active" : ""}`}
                  onClick={() => select(c.id)}
                >
                  <div className="conv-top">
                    <span className="avatar avatar-sm" aria-hidden="true">{(c.contact.name || "?").slice(0, 1)}</span>
                    <span className="conv-name">{c.contact.name || c.contact.username || "—"}</span>
                    <span className="conv-time">{timeAgo(c.last_message_at, lang)}</span>
                  </div>
                  <div className="conv-preview">
                    {c.last_sender ? <span className="conv-sender">{t(senderKey(c.last_sender))}: </span> : null}
                    {shortText(c.last_message, 70) || "—"}
                  </div>
                  <div className="conv-badges">
                    <Badge tone="gray">{t(channelKey(c.channel.type))}</Badge>
                    <Badge tone={STAGE_TONE[c.stage] ?? "gray"}>{t(stageKey(c.stage))}</Badge>
                    {c.status === "human" ? <Badge tone="amber">{t("status_human")}</Badge> : null}
                    {c.pending_discounts > 0 ? (
                      <Badge tone="red">{t("discount_pending")} {lang === "fa" ? toPersianDigits(c.pending_discounts) : c.pending_discounts}</Badge>
                    ) : null}
                  </div>
                </button>
              ))
            )}
          </div>
        </aside>

        <section className="inbox-detail card">
          {!selectedId ? (
            <EmptyState title={t("inbox_pick")} hint={t("inbox_pick_hint")} icon="👈" />
          ) : detailError && !detail ? (
            <ErrorBox message={detailError} onRetry={() => void loadDetail()} retryLabel={t("retry")} />
          ) : !detail || !conv ? (
            <Spinner label={detailLoading ? t("loading") : undefined} />
          ) : (
            <>
              <header className="detail-head">
                <button type="button" className="btn btn-ghost btn-sm back-btn" onClick={() => select(null)}>
                  → {t("back_to_list")}
                </button>
                <div className="detail-title">
                  <span className="avatar" aria-hidden="true">{(conv.contact.name || "?").slice(0, 1)}</span>
                  <div>
                    <div className="detail-name">{conv.contact.name || conv.contact.username || "—"}</div>
                    <div className="detail-sub">
                      <Badge tone="gray">{t(channelKey(conv.channel.type))}</Badge>
                      {conv.contact.username ? <span dir="ltr">@{conv.contact.username}</span> : null}
                    </div>
                  </div>
                </div>
                <div className="detail-controls">
                  <label className="inline-field">
                    <span>{t("stage_label")}</span>
                    <select className="select select-sm" value={conv.stage} onChange={(e) => void patchConversation({ stage: e.target.value as Stage })}>
                      {STAGES.map((s) => (
                        <option key={s} value={s}>{t(stageKey(s))}</option>
                      ))}
                    </select>
                  </label>
                  <label className="inline-field">
                    <span>{t("status_label")}</span>
                    <select className="select select-sm" value={conv.status} onChange={(e) => void patchConversation({ status: e.target.value as ConversationStatus })}>
                      {STATUSES.map((s) => (
                        <option key={s} value={s}>{t(statusKey(s))}</option>
                      ))}
                    </select>
                  </label>
                </div>
              </header>

              <div className={`status-note note-${conv.status}`}>
                {conv.status === "human" ? t("note_human") : conv.status === "closed" ? t("note_closed") : t("note_bot")}
              </div>

              <div className="detail-body">
                <div className="thread">
                  {conv.summary ? (
                    <div className="summary-card">
                      <div className="summary-title">{t("handoff_summary")}</div>
                      <div className="summary-text">{conv.summary}</div>
                    </div>
                  ) : null}

                  {detail.messages.length === 0 ? (
                    <EmptyState title={t("no_messages")} />
                  ) : (
                    detail.messages.map((m) => (
                      <div key={m.id} className={`msg msg-${m.direction} msg-${m.sender}`}>
                        <div className="msg-meta">
                          <span className="msg-sender">{t(senderKey(m.sender))}</span>
                          <span className="msg-time">{formatDateTime(m.created_at, lang)}</span>
                        </div>
                        {m.kind === "voice" ? <div className="voice-tag">🎙 {t("voice_note")}</div> : null}
                        <div className="msg-content">{m.content}</div>
                        {m.direction === "outbound" && m.delivery_status !== "sent" ? (
                          <div className={`msg-delivery delivery-${m.delivery_status}`}>
                            {m.delivery_status === "failed" ? t("delivery_failed") : t("delivery_pending")}
                          </div>
                        ) : null}
                      </div>
                    ))
                  )}
                  <div ref={threadEnd} />

                  {pendingDiscounts.length > 0 ? (
                    <div className="discount-box">
                      <div className="section-title">{t("discount_requests")}</div>
                      {pendingDiscounts.map((d) => (
                        <div key={d.id} className="discount-card">
                          <div className="discount-top">
                            <Badge tone="amber">
                              {lang === "fa" ? `${toPersianDigits(d.requested_percent)}٪` : `${d.requested_percent}%`}
                            </Badge>
                            <Badge tone="amber">{t("discount_pending")}</Badge>
                            <span className="muted small">{timeAgo(d.created_at, lang)}</span>
                          </div>
                          <div className="discount-reason">{d.reason || "—"}</div>
                          <div className="discount-note">{t("discount_safe_note")}</div>
                          {isOwner ? (
                            <div className="discount-actions">
                              <button
                                type="button"
                                className="btn btn-primary btn-sm"
                                disabled={deciding === d.id}
                                onClick={() => void decideDiscount(d, true)}
                              >
                                {t("approve")}
                              </button>
                              <button
                                type="button"
                                className="btn btn-danger-ghost btn-sm"
                                disabled={deciding === d.id}
                                onClick={() => void decideDiscount(d, false)}
                              >
                                {t("reject")}
                              </button>
                            </div>
                          ) : (
                            <div className="discount-note">{t("discount_operator_note")}</div>
                          )}
                        </div>
                      ))}
                    </div>
                  ) : null}

                  {decidedDiscounts.length > 0 ? (
                    <div className="discount-box">
                      <div className="section-title">{t("discount_requests")}</div>
                      {decidedDiscounts.map((d) => (
                        <div key={d.id} className="discount-row">
                          <Badge tone={d.status === "approved" ? "green" : "red"}>
                            {lang === "fa" ? `${toPersianDigits(d.requested_percent)}٪` : `${d.requested_percent}%`}
                          </Badge>
                          <span>{t(d.status === "approved" ? "discount_approved" : "discount_rejected")}</span>
                          <span className="muted small">{d.decided_by_name ?? ""}</span>
                          <span className="muted small">{formatDateTime(d.decided_at, lang)}</span>
                        </div>
                      ))}
                    </div>
                  ) : null}
                </div>

                <aside className="detail-side">
                  <div className="side-card">
                    <div className="section-title">{t("cart_title")}</div>
                    {detail.cart.items.length === 0 ? (
                      <div className="muted small">{t("cart_empty")}</div>
                    ) : (
                      <>
                        <ul className="cart-lines">
                          {detail.cart.items.map((line) => (
                            <li key={line.item_id}>
                              <span className="cart-name">{line.name} × {lang === "fa" ? toPersianDigits(line.quantity) : line.quantity}</span>
                              <span>{line.line_total_label}</span>
                            </li>
                          ))}
                        </ul>
                        <div className="cart-totals">
                          <div><span>{t("cart_subtotal")}</span><span>{detail.cart.subtotal_label}</span></div>
                          {detail.cart.approved_discount ? (
                            <div className="cart-discount">
                              <span>{t("cart_discount")} {lang === "fa" ? toPersianDigits(detail.cart.discount_percent) : detail.cart.discount_percent}٪</span>
                              <span>{detail.cart.discount_label}</span>
                            </div>
                          ) : null}
                          <div className="cart-total"><span>{t("cart_total")}</span><span>{detail.cart.total_label}</span></div>
                        </div>
                      </>
                    )}
                  </div>

                  <div className="side-card">
                    <div className="section-title">{t("inbox_orders")}</div>
                    {(detail.orders ?? []).length === 0 ? (
                      <div className="muted small">{t("inbox_orders_empty")}</div>
                    ) : (
                      <ul className="order-mini-list">
                        {(detail.orders ?? []).map((o) => (
                          <li key={o.id}>
                            <Badge tone={ORDER_TONE[o.status] ?? "gray"}>{t(orderStatusKey(o.status))}</Badge>
                            <span className="small">{o.total_label}</span>
                            {o.flagged_for_review ? <Badge tone="red">{t("order_flagged")}</Badge> : null}
                          </li>
                        ))}
                      </ul>
                    )}
                    <Link className="btn btn-ghost btn-sm btn-block" to="/orders">
                      {t("inbox_orders_all")}
                    </Link>
                  </div>

                  <div className="side-card">
                    <div className="section-title">{t("runs_title")}</div>
                    {detail.runs.length === 0 ? (
                      <div className="muted small">—</div>
                    ) : (
                      <ul className="run-list">
                        {detail.runs.map((run) => (
                          <li key={run.id}>
                            <Badge tone={RUN_TONE[run.status] ?? "gray"}>{t(`run_status_${run.status}`)}</Badge>
                            <span className="muted small">{run.provider}{run.model ? ` · ${run.model}` : ""}</span>
                            <span className="muted small">{timeAgo(run.started_at, lang)}</span>
                          </li>
                        ))}
                      </ul>
                    )}
                    <Link className="btn btn-ghost btn-sm btn-block" to={`/logs?conversation=${encodeURIComponent(conv.id)}`}>
                      {t("open_in_logs")}
                    </Link>
                  </div>

                  <div className="side-card">
                    <div className="section-title">{t("info_title")}</div>
                    <div className="info-row"><span>{t("field_channel")}</span><span>{t(channelKey(conv.channel.type))} · {conv.channel.name}</span></div>
                    <div className="info-row"><span>{t("field_external_id")}</span><span dir="ltr" className="ellipsis">{conv.contact.external_id}</span></div>
                    <div className="info-row"><span>{t("run_started")}</span><span>{formatDateTime(conv.created_at, lang)}</span></div>
                  </div>
                </aside>
              </div>

              <footer className="composer">
                <textarea
                  className="input composer-input"
                  rows={2}
                  maxLength={4000}
                  placeholder={t("reply_placeholder")}
                  value={reply}
                  onChange={(e) => setReply(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" && (e.ctrlKey || e.metaKey)) {
                      e.preventDefault();
                      void sendReply();
                    }
                  }}
                />
                <button type="button" className="btn btn-primary" disabled={sending || !reply.trim()} onClick={() => void sendReply()}>
                  {sending ? t("sending") : t("send")}
                </button>
              </footer>
            </>
          )}
        </section>
      </div>
    </div>
  );
}
