import { useCallback, useEffect, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { api, errorMessage } from "../api";
import { LiveEventWorkflow } from "../components/EventFlowGraph";
import { useDocumentTitle, usePolling } from "../hooks";
import { useI18n } from "../I18nProvider";
import type { AgentEvent, RunSummary } from "../types";
import { ErrorBox, Spinner } from "../ui";

export default function LiveWorkflowPage() {
  const { t } = useI18n();
  useDocumentTitle(t("logs_live_page_title"));

  const [searchParams] = useSearchParams();
  const conversationId = searchParams.get("conversation") ?? "";
  const [events, setEvents] = useState<AgentEvent[]>([]);
  const [runs, setRuns] = useState<RunSummary[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState("");
  const [isFullscreen, setIsFullscreen] = useState(false);

  useEffect(() => {
    const onChange = () => setIsFullscreen(Boolean(document.fullscreenElement));
    document.addEventListener("fullscreenchange", onChange);
    return () => document.removeEventListener("fullscreenchange", onChange);
  }, []);

  async function toggleFullscreen() {
    try {
      if (document.fullscreenElement) await document.exitFullscreen();
      else await document.documentElement.requestFullscreen();
    } catch {
      // Browser denied fullscreen; page still fills the viewport.
    }
  }

  const load = useCallback(async () => {
    try {
      const [logs, runsRes] = await Promise.all([
        api.listAgentLogs({ conversation_id: conversationId || undefined, limit: 200 }),
        api.listAgentRuns({ conversation_id: conversationId || undefined, limit: 100 }),
      ]);
      setEvents(logs.events);
      setRuns(runsRes.runs);
      setError("");
    } catch (err) {
      setError(errorMessage(err, t("unknownError")));
    } finally {
      setLoaded(true);
    }
  }, [conversationId, t]);

  usePolling(load, 2000);

  const backHref = `/logs?tab=events${conversationId ? `&conversation=${encodeURIComponent(conversationId)}` : ""}`;

  return (
    <div className="page page-live">
      <header className="page-head">
        <div>
          <h1>{t("logs_live_page_title")}</h1>
          <p className="muted">{t("logs_live_workflow_hint")}</p>
        </div>
        <div className="live-page-actions">
          <button type="button" className="btn btn-ghost" onClick={() => void toggleFullscreen()}>
            {isFullscreen ? t("logs_fullscreen_exit") : t("logs_fullscreen_enter")}
          </button>
          <button type="button" className="btn btn-ghost" onClick={() => void load()}>
            ↻ {t("refresh")}
          </button>
          <Link className="btn btn-ghost" to={backHref}>
            {t("logs_live_back")}
          </Link>
        </div>
      </header>
      {error ? <ErrorBox message={error} /> : null}
      {!loaded ? <Spinner label={t("loading")} /> : <LiveEventWorkflow events={events} runs={runs} fullPage />}
    </div>
  );
}
