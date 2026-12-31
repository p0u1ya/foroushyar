import { useCallback, useEffect, useState, type FormEvent } from "react";
import { ApiError, api, errorMessage } from "../api";
import { useAuth } from "../auth";
import { widgetSnippet } from "../embed";
import { formatDateTime, toPersianDigits } from "../format";
import { useDocumentTitle } from "../hooks";
import { useI18n } from "../I18nProvider";
import { WEEKDAYS } from "../stages";
import type { AgentSettings, Channel, CannedReply, SettingsResponse, TeamMember, TelegramLinkResponse as TelegramLinkInfo, Tone, WorkingDay, WorkingHours } from "../types";
import { Badge, CopyButton, ErrorBox, Field, Spinner, useToast } from "../ui";

const TONES: { value: Tone; key: string }[] = [
  { value: "friendly", key: "tone_friendly" },
  { value: "professional", key: "tone_professional" },
  { value: "playful", key: "tone_playful" },
];

function normalizeWorkingHours(wh: WorkingHours | undefined): Record<string, WorkingDay | null> {
  const out: Record<string, WorkingDay | null> = {};
  for (const day of WEEKDAYS) {
    const value = wh?.[day.key];
    out[day.key] = value && value.open && value.close ? { open: value.open, close: value.close } : null;
  }
  return out;
}

export default function Settings() {
  const { t, lang } = useI18n();
  const { isOwner } = useAuth();
  const toast = useToast();
  useDocumentTitle(t("settings_title"));

  const [meta, setMeta] = useState<SettingsResponse | null>(null);
  const [form, setForm] = useState<AgentSettings | null>(null);
  const [team, setTeam] = useState<TeamMember[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);

  const loadAll = useCallback(async () => {
    try {
      const [res, teamRes] = await Promise.all([api.getSettings(), api.listTeam()]);
      setMeta(res);
      setForm((prev) => prev ?? { ...res.settings, working_hours: normalizeWorkingHours(res.settings.working_hours), canned_replies: res.settings.canned_replies ?? [] });
      setTeam(teamRes.members);
      setError("");
    } catch (err) {
      setError(errorMessage(err, t("unknownError")));
    } finally {
      setLoaded(true);
    }
  }, [t]);

  const reloadMeta = useCallback(async () => {
    try {
      const res = await api.getSettings();
      setMeta(res);
    } catch (err) {
      toast.push(errorMessage(err, t("unknownError")), "error");
    }
  }, [t, toast]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  if (!loaded) return <Spinner label={t("loading")} />;
  if (!meta || !form) {
    return (
      <div className="page">
        <ErrorBox message={error || t("unknownError")} onRetry={() => void loadAll()} retryLabel={t("retry")} />
      </div>
    );
  }

  const readOnly = !isOwner;
  const patch = (p: Partial<AgentSettings>) => setForm((f) => (f ? { ...f, ...p } : f));

  function setDay(key: string, day: WorkingDay | null) {
    setForm((f) => (f ? { ...f, working_hours: { ...f.working_hours, [key]: day } } : f));
  }

  function updateReply(index: number, p: Partial<CannedReply>) {
    setForm((f) => (f ? { ...f, canned_replies: f.canned_replies.map((r, i) => (i === index ? { ...r, ...p } : r)) } : f));
  }

  function addReply() {
    setForm((f) => (f && f.canned_replies.length < 30 ? { ...f, canned_replies: [...f.canned_replies, { key: "", title: "", text: "" }] } : f));
  }

  function removeReply(index: number) {
    setForm((f) => (f ? { ...f, canned_replies: f.canned_replies.filter((_, i) => i !== index) } : f));
  }

  async function save(e: FormEvent) {
    e.preventDefault();
    if (!form || readOnly) return;
    setSaving(true);
    try {
      const updated = await api.updateSettings({ ...form, working_hours: normalizeWorkingHours(form.working_hours) });
      setForm({ ...updated, working_hours: normalizeWorkingHours(updated.working_hours), canned_replies: updated.canned_replies ?? [] });
      toast.push(t("settings_saved"), "ok");
    } catch (err) {
      toast.push(errorMessage(err, t("settings_save_failed")), "error");
    } finally {
      setSaving(false);
    }
  }

  const publicBase = meta.public_base_url || (typeof window !== "undefined" ? window.location.origin : "");

  return (
    <div className="page">
      <header className="page-head">
        <div>
          <h1>{t("settings_title")}</h1>
          <p className="muted">{t("settings_subtitle")}</p>
        </div>
      </header>

      {readOnly ? <div className="status-note note-human">{t("operator_readonly")}</div> : null}

      <form className="stack" onSubmit={(e) => void save(e)}>
        <section className="card">
          <div className="card-head">
            <h3>{t("sec_agent")}</h3>
            {form.updated_at ? <span className="muted small">{t("last_updated", { time: formatDateTime(form.updated_at, lang) })}</span> : null}
          </div>

          <fieldset className="plain-fieldset" disabled={readOnly}>
            <div className="form-row">
              <div className="field">
                <span className="field-label">{t("tone")}</span>
                <div className="pill-group" role="radiogroup" aria-label={t("tone")}>
                  {TONES.map((tone) => (
                    <button
                      key={tone.value}
                      type="button"
                      role="radio"
                      aria-checked={form.tone === tone.value}
                      className={`pill ${form.tone === tone.value ? "active" : ""}`}
                      onClick={() => patch({ tone: tone.value })}
                    >
                      {t(tone.key)}
                    </button>
                  ))}
                </div>
              </div>
              <Field label={t("language_label")}>
                <select className="select" value={form.language} onChange={(e) => patch({ language: e.target.value as "fa" | "en" })}>
                  <option value="fa">{t("language_fa")}</option>
                  <option value="en">{t("language_en")}</option>
                </select>
              </Field>
            </div>

            <div className="field">
              <span className="field-label">{t("discount_cap", { percent: lang === "fa" ? toPersianDigits(form.discount_cap_percent) : form.discount_cap_percent })}</span>
              <div className="range-row">
                <input type="range" min={0} max={50} step={1} value={Math.min(50, form.discount_cap_percent)} onChange={(e) => patch({ discount_cap_percent: Number(e.target.value) })} />
                <input className="input input-narrow" type="number" min={0} max={100} value={form.discount_cap_percent} onChange={(e) => patch({ discount_cap_percent: Math.max(0, Math.min(100, Number(e.target.value) || 0)) })} />
              </div>
              <span className="field-hint">{t("discount_cap_hint")}</span>
            </div>

            <Field label={t("delivery_policy")} hint={t("delivery_policy_hint")}>
              <textarea className="input" rows={2} maxLength={1000} value={form.delivery_policy} onChange={(e) => patch({ delivery_policy: e.target.value })} />
            </Field>

            <div className="field">
              <span className="field-label">{t("working_hours")}</span>
              <div className="wh-grid">
                {WEEKDAYS.map((day) => {
                  const value = form.working_hours[day.key] ?? null;
                  const closed = value === null;
                  return (
                    <div key={day.key} className={`wh-row ${closed ? "wh-closed" : ""}`}>
                      <span className="wh-day">{lang === "fa" ? day.fa : day.en}</span>
                      <label className="check">
                        <input
                          type="checkbox"
                          checked={closed}
                          onChange={(e) => setDay(day.key, e.target.checked ? null : { open: "10:00", close: "20:00" })}
                        />
                        <span>{t("closed_day")}</span>
                      </label>
                      <input
                        className="input input-time"
                        type="time"
                        dir="ltr"
                        disabled={closed}
                        aria-label={`${day.en} ${t("field_open")}`}
                        value={value?.open ?? "10:00"}
                        onChange={(e) => setDay(day.key, { open: e.target.value || "10:00", close: value?.close ?? "20:00" })}
                      />
                      <span className="muted">—</span>
                      <input
                        className="input input-time"
                        type="time"
                        dir="ltr"
                        disabled={closed}
                        aria-label={`${day.en} ${t("field_close")}`}
                        value={value?.close ?? "20:00"}
                        onChange={(e) => setDay(day.key, { open: value?.open ?? "10:00", close: e.target.value || "20:00" })}
                      />
                    </div>
                  );
                })}
              </div>
              <span className="field-hint">{t("working_hours_hint")}</span>
            </div>

            <div className="field">
              <span className="field-label">{t("canned_replies")}</span>
              <span className="field-hint">{t("canned_hint")}</span>
              <div className="canned-list">
                {form.canned_replies.map((reply, index) => (
                  <div key={index} className="canned-row">
                    <input className="input canned-key" dir="ltr" placeholder={t("canned_key")} value={reply.key} maxLength={40} onChange={(e) => updateReply(index, { key: e.target.value })} aria-label={t("canned_key")} />
                    <input className="input" placeholder={t("canned_title")} value={reply.title} maxLength={80} onChange={(e) => updateReply(index, { title: e.target.value })} aria-label={t("canned_title")} />
                    <input className="input canned-text" placeholder={t("canned_text")} value={reply.text} maxLength={1000} onChange={(e) => updateReply(index, { text: e.target.value })} aria-label={t("canned_text")} />
                    <button type="button" className="btn btn-danger-ghost btn-sm" onClick={() => removeReply(index)}>{t("delete")}</button>
                  </div>
                ))}
              </div>
              <button type="button" className="btn btn-ghost btn-sm" onClick={addReply} disabled={form.canned_replies.length >= 30}>＋ {t("canned_add")}</button>
            </div>

            <div className="field">
              <span className="field-label">{t("followup_section")}</span>
              <label className="check">
                <input type="checkbox" checked={form.follow_up_enabled} onChange={(e) => patch({ follow_up_enabled: e.target.checked })} />
                <span>{t("followup_enabled")}</span>
              </label>
              <div className="form-row form-row-3">
                <Field label={t("followup_delay")} hint={t("followup_delay_hint")}>
                  <input className="input" type="number" min={1} max={720} value={form.follow_up_delay_hours} onChange={(e) => patch({ follow_up_delay_hours: Number(e.target.value) || 1 })} />
                </Field>
                <Field label={t("followup_attempts")}>
                  <input className="input" type="number" min={0} max={10} value={form.follow_up_max_attempts} onChange={(e) => patch({ follow_up_max_attempts: Number(e.target.value) || 0 })} />
                </Field>
                <Field label={t("followup_per24")}>
                  <input className="input" type="number" min={0} max={20} value={form.follow_up_max_per_24h} onChange={(e) => patch({ follow_up_max_per_24h: Number(e.target.value) || 0 })} />
                </Field>
              </div>
            </div>

            <div className="field">
              <span className="field-label">{t("reminder_hours_before")}</span>
              <span className="field-hint">{t("reminder_hours_hint")}</span>
              <div className="form-row">
                <input
                  className="input"
                  type="number"
                  min={0}
                  max={168}
                  aria-label={t("reminder_hours_before")}
                  value={form.reminder_hours_before}
                  onChange={(e) => patch({ reminder_hours_before: Number(e.target.value) || 0 })}
                />
                <Field label={t("reminder_text")} hint={t("reminder_text_hint")}>
                  <textarea className="input" rows={2} maxLength={500} value={form.reminder_text} onChange={(e) => patch({ reminder_text: e.target.value })} />
                </Field>
              </div>
            </div>
          </fieldset>

          {readOnly ? null : (
            <div className="form-actions">
              <button type="submit" className="btn btn-primary" disabled={saving}>{saving ? t("saving") : t("save_settings")}</button>
            </div>
          )}
        </section>
      </form>

      <ChannelsSection meta={meta} isOwner={isOwner} publicBase={publicBase} onChanged={reloadMeta} />

      <NotificationsSection meta={meta} isOwner={isOwner} onChanged={reloadMeta} />

      <TeamSection members={team} isOwner={isOwner} onChanged={loadAll} />
    </div>
  );
}

// --- Channels ---------------------------------------------------------------

function ChannelsSection({ meta, isOwner, publicBase, onChanged }: { meta: SettingsResponse; isOwner: boolean; publicBase: string; onChanged: () => Promise<void> }) {
  const { t } = useI18n();
  const toast = useToast();
  const [webName, setWebName] = useState("");
  const [tgName, setTgName] = useState("");
  const [tgToken, setTgToken] = useState("");
  const [busy, setBusy] = useState("");

  async function run(key: string, action: () => Promise<unknown>, okMessage?: string) {
    setBusy(key);
    try {
      await action();
      if (okMessage) toast.push(okMessage, "ok");
      await onChanged();
    } catch (err) {
      toast.push(errorMessage(err, t("unknownError")), "error");
    } finally {
      setBusy("");
    }
  }

  function addWeb(e: FormEvent) {
    e.preventDefault();
    void run("web", async () => {
      await api.createWebChannel(webName.trim());
      setWebName("");
    }, t("saved"));
  }

  function connectTelegram(e: FormEvent) {
    e.preventDefault();
    void run("telegram", async () => {
      await api.connectTelegram(tgName.trim(), tgToken.trim());
      setTgName("");
      setTgToken("");
    }, t("saved"));
  }

  function disable(channel: Channel) {
    if (!window.confirm(t("channel_disable_confirm", { name: channel.name }))) return;
    void run(`disable-${channel.id}`, () => api.disableChannel(channel.id), t("channel_disabled"));
  }

  return (
    <section className="card">
      <h3>{t("sec_channels")}</h3>
      <p className="muted small">{t("channels_hint")}</p>

      <div className="channel-list">
        {meta.channels.map((channel) => (
          <div key={channel.id} className="channel-card">
            <div className="channel-head">
              <div className="channel-title">
                <Badge tone={channel.type === "telegram" ? "blue" : "violet"}>{t(`channel_${channel.type}`)}</Badge>
                <strong>{channel.name}</strong>
                <Badge tone={channel.status === "active" ? "green" : "gray"}>{t(channel.status === "active" ? "channel_status_active" : "channel_status_disabled")}</Badge>
              </div>
              {isOwner && channel.status === "active" ? (
                <button type="button" className="btn btn-danger-ghost btn-sm" disabled={busy === `disable-${channel.id}`} onClick={() => disable(channel)}>
                  {t("channel_disable")}
                </button>
              ) : null}
            </div>

            <div className="info-row">
              <span>{t("channel_id")}</span>
              <span className="key-line">
                <code dir="ltr">{channel.id}</code>
                <CopyButton text={channel.id} label={t("copy")} copiedLabel={t("copied")} />
              </span>
            </div>

            {channel.type === "web" ? (
              <>
                <div className="info-row">
                  <span>{t("channel_public_key")}</span>
                  <span className="key-line">
                    <code dir="ltr">{channel.public_key}</code>
                    <CopyButton text={channel.public_key} label={t("copy")} copiedLabel={t("copied")} />
                  </span>
                </div>
                <div className="snippet-block">
                  <div className="section-title">{t("channel_embed")}</div>
                  <pre className="snippet" dir="ltr">{widgetSnippet(publicBase, channel.public_key)}</pre>
                  <div className="snippet-foot">
                    <span className="muted small">{t("channel_embed_hint")}</span>
                    <CopyButton text={widgetSnippet(publicBase, channel.public_key)} label={t("copy")} copiedLabel={t("copied")} />
                  </div>
                </div>
              </>
            ) : null}

            {channel.type === "telegram" ? (
              <>
                <div className="info-row">
                  <span>{t("channel_bot_username")}</span>
                  <span dir="ltr">{channel.bot_username ? `@${channel.bot_username}` : "—"}</span>
                </div>
                <div className="info-row">
                  <span>{t("channel_webhook_url")}</span>
                  <span className="key-line">
                    {channel.webhook_configured && channel.webhook_url ? (
                      <>
                        <Badge tone="green">{t("channel_webhook_ok")}</Badge>
                        <code dir="ltr">{channel.webhook_url}</code>
                      </>
                    ) : (
                      <Badge tone="amber">{t("channel_webhook_missing")}</Badge>
                    )}
                  </span>
                </div>
                {!channel.webhook_configured ? (
                  <div className="info-row">
                    <span>{t("channel_webhook_path_hint")}</span>
                    <span className="key-line">
                      <code dir="ltr">{`/webhooks/telegram/${channel.id}`}</code>
                      <CopyButton text={`/webhooks/telegram/${channel.id}`} label={t("copy")} copiedLabel={t("copied")} />
                    </span>
                  </div>
                ) : null}
                {isOwner ? (
                  <div className="channel-actions">
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      disabled={busy === `hook-${channel.id}` || !meta.telegram_webhook_base_configured}
                      onClick={() => void run(`hook-${channel.id}`, () => api.registerTelegramWebhook(channel.id), t("channel_webhook_ok"))}
                    >
                      {t("channel_register_webhook")}
                    </button>
                    {!meta.telegram_webhook_base_configured ? <span className="muted small">{t("channel_webhook_base_missing")}</span> : null}
                  </div>
                ) : null}
              </>
            ) : null}
          </div>
        ))}
      </div>

      {isOwner ? (
        <div className="channel-forms">
          <form className="channel-form" onSubmit={addWeb}>
            <div className="section-title">{t("channel_add_web")}</div>
            <div className="inline-form">
              <input className="input" placeholder={t("channel_web_name")} value={webName} onChange={(e) => setWebName(e.target.value)} maxLength={80} />
              <button type="submit" className="btn btn-primary" disabled={busy === "web"}>{t("add")}</button>
            </div>
          </form>

          <form className="channel-form" onSubmit={connectTelegram}>
            <div className="section-title">{t("channel_connect_telegram")}</div>
            <div className="inline-form">
              <input className="input" placeholder={t("channel_telegram_name")} value={tgName} onChange={(e) => setTgName(e.target.value)} maxLength={80} />
              <input className="input" dir="ltr" placeholder={t("channel_bot_token")} value={tgToken} onChange={(e) => setTgToken(e.target.value)} maxLength={200} required />
              <button type="submit" className="btn btn-primary" disabled={busy === "telegram"}>{t("add")}</button>
            </div>
            <span className="field-hint">{t("channel_bot_token_hint")}</span>
          </form>
        </div>
      ) : null}

      <div className="note-box">
        <Badge tone="gray">{t("channel_instagram")}</Badge>
        <span className="muted small">{t("channel_instagram_soon")}</span>
      </div>
    </section>
  );
}

// --- Team -------------------------------------------------------------------

function TeamSection({ members, isOwner, onChanged }: { members: TeamMember[]; isOwner: boolean; onChanged: () => Promise<void> }) {
  const { t, lang } = useI18n();
  const toast = useToast();
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [role, setRole] = useState<"operator" | "owner">("operator");
  const [busy, setBusy] = useState(false);

  async function add(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    try {
      await api.createMember({ name: name.trim(), email: email.trim(), password, role });
      setName("");
      setEmail("");
      setPassword("");
      setRole("operator");
      toast.push(t("team_added"), "ok");
      await onChanged();
    } catch (err) {
      toast.push(errorMessage(err, t("unknownError")), "error");
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="card">
      <h3>{t("sec_team")}</h3>
      <div className="table-wrap">
        <table className="table">
          <thead>
            <tr>
              <th>{t("team_name")}</th>
              <th>{t("team_email")}</th>
              <th>{t("team_role")}</th>
              <th>{t("run_started")}</th>
            </tr>
          </thead>
          <tbody>
            {members.map((m) => (
              <tr key={m.id}>
                <td>{m.name}</td>
                <td dir="ltr">{m.email}</td>
                <td><Badge tone={m.role === "owner" ? "violet" : "blue"}>{t(m.role === "owner" ? "owner" : "operator")}</Badge></td>
                <td className="nowrap">{formatDateTime(m.created_at, lang)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      {isOwner ? (
        <form className="team-form" onSubmit={(e) => void add(e)}>
          <div className="section-title">{t("team_add")}</div>
          <div className="inline-form">
            <input className="input" placeholder={t("team_name")} value={name} onChange={(e) => setName(e.target.value)} required minLength={2} maxLength={100} />
            <input className="input" dir="ltr" type="email" placeholder={t("team_email")} value={email} onChange={(e) => setEmail(e.target.value)} required />
            <input className="input" dir="ltr" type="password" placeholder={t("team_password")} value={password} onChange={(e) => setPassword(e.target.value)} required minLength={8} autoComplete="new-password" />
            <select className="select" value={role} onChange={(e) => setRole(e.target.value as "operator" | "owner")} aria-label={t("team_role")}>
              <option value="operator">{t("team_role_operator")}</option>
              <option value="owner">{t("team_role_owner")}</option>
            </select>
            <button type="submit" className="btn btn-primary" disabled={busy}>{t("team_add")}</button>
          </div>
        </form>
      ) : (
        <p className="muted small">{t("team_owner_only")}</p>
      )}
    </section>
  );
}

// --- Owner notifications ----------------------------------------------------

function NotificationsSection({ meta, isOwner, onChanged }: { meta: SettingsResponse; isOwner: boolean; onChanged: () => Promise<void> }) {
  const { t } = useI18n();
  const toast = useToast();
  const [webhook, setWebhook] = useState(meta.settings.owner_webhook_url || "");
  const [link, setLink] = useState<TelegramLinkInfo | null>(null);
  const [busy, setBusy] = useState("");
  const linked = Boolean(meta.settings.owner_telegram_linked);
  const hasTelegram = meta.channels.some((c) => c.type === "telegram" && c.status === "active");

  useEffect(() => {
    setWebhook(meta.settings.owner_webhook_url || "");
  }, [meta.settings.owner_webhook_url]);

  async function getLink() {
    setBusy("link");
    try {
      const res = await api.createTelegramLink();
      setLink(res);
    } catch (err) {
      toast.push(err instanceof ApiError && err.code === "no_telegram_channel" ? t("notif_no_channel") : errorMessage(err, t("unknownError")), "error");
    } finally {
      setBusy("");
    }
  }

  async function unlink() {
    setBusy("unlink");
    try {
      await api.unlinkTelegram();
      setLink(null);
      toast.push(t("notif_unlinked_toast"), "ok");
      await onChanged();
    } catch (err) {
      toast.push(errorMessage(err, t("unknownError")), "error");
    } finally {
      setBusy("");
    }
  }

  async function saveWebhook() {
    setBusy("webhook");
    try {
      // Read the latest settings first: `meta.settings` can be stale after
      // edits from another tab/operator, and PUT replaces the whole object.
      const latest = await api.getSettings();
      await api.updateSettings({ ...latest.settings, owner_webhook_url: webhook.trim() });
      toast.push(t("notif_webhook_saved"), "ok");
      await onChanged();
    } catch (err) {
      toast.push(errorMessage(err, t("unknownError")), "error");
    } finally {
      setBusy("");
    }
  }

  async function sendTest() {
    setBusy("test");
    try {
      const res = await api.testNotification();
      toast.push(t("notif_test_ok", { sinks: res.sent.join(" + ") }), "ok");
    } catch (err) {
      toast.push(err instanceof ApiError && err.code === "no_notification_sink" ? t("notif_no_sink") : t("notif_test_failed"), "error");
    } finally {
      setBusy("");
    }
  }

  return (
    <section className="card">
      <div className="card-head">
        <div>
          <h2>{t("notif_title")}</h2>
          <p className="muted">{t("notif_subtitle")}</p>
        </div>
      </div>

      <div className="field">
        <span className="field-label">{t("notif_telegram")}</span>
        {linked ? (
          <>
            <div className="notif-status">
              <Badge tone="green">{t("notif_telegram_linked")}</Badge>
            </div>
            {isOwner ? (
              <button type="button" className="btn btn-danger-ghost btn-sm" disabled={busy === "unlink"} onClick={() => void unlink()}>
                {t("notif_unlink")}
              </button>
            ) : null}
          </>
        ) : (
          <>
            <div className="notif-status">
              <Badge tone="gray">{t("notif_telegram_not_linked")}</Badge>
            </div>
            {!hasTelegram ? (
              <span className="field-hint">{t("notif_no_channel")}</span>
            ) : isOwner ? (
              <>
                <button type="button" className="btn btn-ghost btn-sm" disabled={busy === "link"} onClick={() => void getLink()}>
                  {t("notif_get_code")}
                </button>
                {link ? (
                  <div className="notif-link">
                    <div className="notif-code">
                      <code dir="ltr">{link.code}</code>
                      <CopyButton text={link.code} label={t("copy")} copiedLabel={t("copied")} />
                    </div>
                    <span className="field-hint">{t("notif_code_hint", { code: link.code })}</span>
                    <a className="btn btn-ghost btn-sm" href={link.deep_link} target="_blank" rel="noreferrer">
                      {t("notif_open_bot")} ↗
                    </a>
                  </div>
                ) : null}
              </>
            ) : null}
          </>
        )}
      </div>

      <div className="field">
        <span className="field-label">{t("notif_webhook")}</span>
        <span className="field-hint">{t("notif_webhook_hint")}</span>
        <div className="notif-webhook">
          <input
            className="input"
            dir="ltr"
            placeholder="https://example.com/hooks/foroushyar"
            value={webhook}
            maxLength={500}
            disabled={!isOwner}
            onChange={(e) => setWebhook(e.target.value)}
          />
          {isOwner ? (
            <button type="button" className="btn btn-primary btn-sm" disabled={busy === "webhook"} onClick={() => void saveWebhook()}>
              {t("notif_save_webhook")}
            </button>
          ) : null}
        </div>
      </div>

      {isOwner ? (
        <div className="form-actions">
          <button type="button" className="btn btn-ghost" disabled={busy === "test"} onClick={() => void sendTest()}>
            {t("notif_test")}
          </button>
        </div>
      ) : null}
    </section>
  );
}
