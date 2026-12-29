import { useCallback, useState, type DragEvent } from "react";
import { Link } from "react-router-dom";
import { api, errorMessage } from "../api";
import { shortText, timeAgo } from "../format";
import { useDocumentTitle, usePolling } from "../hooks";
import { useI18n } from "../I18nProvider";
import { channelKey, isStage, STAGES, stageKey } from "../stages";
import type { Conversation, Stage } from "../types";
import { Badge, EmptyState, ErrorBox, Spinner, useToast } from "../ui";

export default function Kanban() {
  const { t, lang } = useI18n();
  const toast = useToast();
  useDocumentTitle(t("kanban_title"));

  const [items, setItems] = useState<Conversation[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState("");
  const [dragOver, setDragOver] = useState<Stage | null>(null);
  const [draggingId, setDraggingId] = useState<string | null>(null);

  const load = useCallback(async () => {
    try {
      const res = await api.listConversations({ limit: 200 });
      setItems(res.conversations);
      setError("");
    } catch (err) {
      setError(errorMessage(err, t("unknownError")));
    } finally {
      setLoaded(true);
    }
  }, [t]);

  usePolling(load, 15000);

  async function move(id: string, to: Stage) {
    const current = items.find((c) => c.id === id);
    if (!current || current.stage === to) return;
    const previous = items;
    setItems((prev) => prev.map((c) => (c.id === id ? { ...c, stage: to } : c)));
    try {
      await api.updateConversation(id, { stage: to });
      toast.push(t("kanban_updated"), "ok");
      await load();
    } catch (err) {
      setItems(previous);
      toast.push(errorMessage(err, t("kanban_failed")), "error");
    }
  }

  function onDragStart(e: DragEvent<HTMLElement>, id: string) {
    e.dataTransfer.setData("text/plain", id);
    e.dataTransfer.effectAllowed = "move";
    setDraggingId(id);
  }

  function onDrop(e: DragEvent<HTMLElement>, stage: Stage) {
    e.preventDefault();
    const id = e.dataTransfer.getData("text/plain") || draggingId;
    setDragOver(null);
    setDraggingId(null);
    if (id) void move(id, stage);
  }

  if (!loaded) return <Spinner label={t("loading")} />;

  return (
    <div className="page">
      <header className="page-head">
        <div>
          <h1>{t("kanban_title")}</h1>
          <p className="muted">{t("kanban_subtitle")} — {t("kanban_drag_hint")}</p>
        </div>
        <button type="button" className="btn btn-ghost" onClick={() => void load()}>
          ↻ {t("refresh")}
        </button>
      </header>

      {error ? <ErrorBox message={error} onRetry={() => void load()} retryLabel={t("retry")} /> : null}

      <div className="board">
        {STAGES.map((stage) => {
          const cards = items.filter((c) => c.stage === stage);
          return (
            <section
              key={stage}
              className={`board-col board-${stage} ${dragOver === stage ? "drag-over" : ""}`}
              onDragOver={(e) => {
                e.preventDefault();
                e.dataTransfer.dropEffect = "move";
                if (dragOver !== stage) setDragOver(stage);
              }}
              onDragLeave={(e) => {
                if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setDragOver(null);
              }}
              onDrop={(e) => onDrop(e, stage)}
              aria-label={t(stageKey(stage))}
            >
              <header className="board-col-head">
                <span className="board-dot" aria-hidden="true" />
                <h3>{t(stageKey(stage))}</h3>
                <span className="board-count">{cards.length}</span>
              </header>
              <div className="board-cards">
                {cards.length === 0 ? (
                  <div className="board-empty">{dragOver === stage ? t("kanban_move_to") : t("kanban_empty")}</div>
                ) : (
                  cards.map((c) => (
                    <article
                      key={c.id}
                      className={`kanban-card ${draggingId === c.id ? "dragging" : ""}`}
                      draggable
                      onDragStart={(e) => onDragStart(e, c.id)}
                      onDragEnd={() => {
                        setDraggingId(null);
                        setDragOver(null);
                      }}
                    >
                      <div className="kanban-top">
                        <span className="kanban-name">{c.contact.name || c.contact.username || "—"}</span>
                        <span className="kanban-time">{timeAgo(c.last_message_at, lang)}</span>
                      </div>
                      <div className="kanban-msg">{shortText(c.last_message, 90) || "—"}</div>
                      <div className="kanban-badges">
                        <Badge tone="gray">{t(channelKey(c.channel.type))}</Badge>
                        {c.status === "human" ? <Badge tone="amber">{t("status_human")}</Badge> : null}
                        {c.pending_discounts > 0 ? <Badge tone="red">{t("discount_pending")}</Badge> : null}
                      </div>
                      <div className="kanban-foot">
                        <select
                          className="select select-sm"
                          value={c.stage}
                          aria-label={t("kanban_move_to")}
                          onChange={(e) => {
                            const next = e.target.value;
                            if (isStage(next)) void move(c.id, next);
                          }}
                        >
                          {STAGES.map((s) => (
                            <option key={s} value={s}>{t("kanban_move_to")}: {t(stageKey(s))}</option>
                          ))}
                        </select>
                        <Link className="btn btn-ghost btn-sm" to={`/inbox?c=${encodeURIComponent(c.id)}`} draggable={false}>
                          {t("kanban_open")}
                        </Link>
                      </div>
                    </article>
                  ))
                )}
              </div>
            </section>
          );
        })}
      </div>

      {items.length === 0 && !error ? <EmptyState title={t("inbox_empty")} icon="🗂" /> : null}
    </div>
  );
}
