import { useState, type FormEvent } from "react";
import { Navigate, useNavigate } from "react-router-dom";
import { api, errorMessage } from "../api";
import { useAuth } from "../auth";
import { useI18n } from "../I18nProvider";

type Mode = "login" | "signup";

export default function Login() {
  const { user, signIn } = useAuth();
  const { t, lang, setLang } = useI18n();
  const navigate = useNavigate();
  const [mode, setMode] = useState<Mode>("login");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [name, setName] = useState("");
  const [businessName, setBusinessName] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  if (user) return <Navigate to="/" replace />;

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError("");
    setBusy(true);
    try {
      const res =
        mode === "login"
          ? await api.login(email.trim(), password)
          : await api.signup({ business_name: businessName.trim(), name: name.trim(), email: email.trim(), password });
      signIn(res);
      navigate("/", { replace: true });
    } catch (err) {
      setError(errorMessage(err, t(mode === "login" ? "login_failed" : "signup_failed")));
    } finally {
      setBusy(false);
    }
  }

  function switchMode(next: Mode) {
    setMode(next);
    setError("");
  }

  return (
    <div className="auth-page">
      <div className="auth-hero">
        <div className="auth-brand">
          <span className="brand-mark brand-mark-lg" aria-hidden="true">ف</span>
          <span>{t("appName")}</span>
        </div>
        <h1>{t("tagline")}</h1>
        <ul className="auth-points">
          <li>{t("auth_hero_1")}</li>
          <li>{t("auth_hero_2")}</li>
          <li>{t("auth_hero_3")}</li>
        </ul>
        <div className="auth-hero-foot">
          <button type="button" className="btn btn-ghost-light btn-sm" onClick={() => setLang(lang === "fa" ? "en" : "fa")}>
            {lang === "fa" ? "English" : "فارسی"}
          </button>
        </div>
      </div>

      <div className="auth-panel">
        <div className="auth-card">
          <div className="tabs" role="tablist">
            <button type="button" role="tab" aria-selected={mode === "login"} className={`tab ${mode === "login" ? "active" : ""}`} onClick={() => switchMode("login")}>
              {t("tab_login")}
            </button>
            <button type="button" role="tab" aria-selected={mode === "signup"} className={`tab ${mode === "signup" ? "active" : ""}`} onClick={() => switchMode("signup")}>
              {t("tab_signup")}
            </button>
          </div>

          <h2>{t(mode === "login" ? "login_title" : "signup_title")}</h2>
          <p className="muted">{t(mode === "login" ? "login_subtitle" : "signup_subtitle")}</p>

          <form className="form" onSubmit={(e) => void submit(e)}>
            {mode === "signup" ? (
              <>
                <label className="field">
                  <span className="field-label">{t("field_business_name")}</span>
                  <input value={businessName} onChange={(e) => setBusinessName(e.target.value)} required minLength={2} maxLength={120} autoComplete="organization" />
                </label>
                <label className="field">
                  <span className="field-label">{t("field_name")}</span>
                  <input value={name} onChange={(e) => setName(e.target.value)} required minLength={2} maxLength={100} autoComplete="name" />
                </label>
              </>
            ) : null}
            <label className="field">
              <span className="field-label">{t("field_email")}</span>
              <input type="email" dir="ltr" value={email} onChange={(e) => setEmail(e.target.value)} required autoComplete="email" placeholder="you@example.com" />
            </label>
            <label className="field">
              <span className="field-label">{t("field_password")}</span>
              <input
                type="password"
                dir="ltr"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                required
                minLength={8}
                autoComplete={mode === "login" ? "current-password" : "new-password"}
                placeholder={t("password_hint")}
              />
            </label>
            {error ? <div className="error-box" role="alert">{error}</div> : null}
            <button type="submit" className="btn btn-primary btn-block" disabled={busy}>
              {busy ? t("loading") : t(mode === "login" ? "submit_login" : "submit_signup")}
            </button>
          </form>

          {mode === "login" ? <div className="demo-hint">{t("demo_hint")}</div> : null}
        </div>
      </div>
    </div>
  );
}
