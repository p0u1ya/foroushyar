import { NavLink, Outlet, useNavigate } from "react-router-dom";
import { useAuth } from "../auth";
import { useI18n } from "../I18nProvider";
import { useDocumentTitle } from "../hooks";

const NAV = [
  { to: "/", key: "nav_dashboard", end: true, icon: "M3 13h8V3H3v10zm0 8h8v-6H3v6zm10 0h8V11h-8v10zm0-18v6h8V3h-8z" },
  { to: "/inbox", key: "nav_inbox", end: false, icon: "M20 2H4a2 2 0 0 0-2 2v18l4-4h14a2 2 0 0 0 2-2V4a2 2 0 0 0-2-2z" },
  { to: "/kanban", key: "nav_kanban", end: false, icon: "M3 3h5v18H3V3zm7 0h5v12h-5V3zm7 0h4v8h-4V3z" },
  { to: "/orders", key: "nav_orders", end: false, icon: "M7 4h10l1 3H6l1-3zm-2 5h14v11H5V9zm3 3v2h8v-2H8z" },
  { to: "/appointments", key: "nav_appointments", end: false, icon: "M7 2v2H5a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2V6a2 2 0 0 0-2-2h-2V2h-2v2H9V2H7zm12 8v10H5V10h14zM7 12v2h2v-2H7zm4 0v2h2v-2h-2zm4 0v2h2v-2h-2z" },
  { to: "/catalog", key: "nav_catalog", end: false, icon: "M21 8l-9-5-9 5 9 5 9-5zm-9 7l-7-3.9V17l7 4 7-4v-5.9L12 15z" },
  { to: "/logs", key: "nav_logs", end: false, icon: "M4 5h16v2H4V5zm0 6h16v2H4v-2zm0 6h10v2H4v-2z" },
  { to: "/settings", key: "nav_settings", end: false, icon: "M19.4 13a7.8 7.8 0 0 0 0-2l2-1.6-2-3.4-2.4 1a7.6 7.6 0 0 0-1.7-1L15 3h-4l-.3 2.6a7.6 7.6 0 0 0-1.7 1l-2.4-1-2 3.4 2 1.6a7.8 7.8 0 0 0 0 2l-2 1.6 2 3.4 2.4-1a7.6 7.6 0 0 0 1.7 1L11 21h4l.3-2.6a7.6 7.6 0 0 0 1.7-1l2.4 1 2-3.4-2-1.6zM13 15.5A3.5 3.5 0 1 1 13 8.5a3.5 3.5 0 0 1 0 7z" },
];

export default function Layout() {
  const { user, business, isOwner, signOut } = useAuth();
  const { lang, setLang, t } = useI18n();
  const navigate = useNavigate();
  useDocumentTitle("");

  function logout() {
    signOut();
    navigate("/login", { replace: true });
  }

  return (
    <div className="shell">
      <aside className="sidebar">
        <div className="brand">
          <span className="brand-mark" aria-hidden="true">ف</span>
          <div>
            <div className="brand-name">{t("appName")}</div>
            <div className="brand-sub">{business?.name ?? ""}</div>
          </div>
        </div>
        <nav className="nav" aria-label="main">
          {NAV.map((item) => (
            <NavLink
              key={item.to}
              to={item.to}
              end={item.end}
              className={({ isActive }) => `nav-item ${isActive ? "active" : ""}`}
            >
              <svg viewBox="0 0 24 24" width="18" height="18" aria-hidden="true">
                <path d={item.icon} fill="currentColor" />
              </svg>
              <span>{t(item.key)}</span>
            </NavLink>
          ))}
        </nav>
        <div className="sidebar-foot">
          <div className="user-chip">
            <span className="avatar" aria-hidden="true">{(user?.name ?? "?").slice(0, 1)}</span>
            <div className="user-meta">
              <div className="user-name">{user?.name}</div>
              <div className="user-role">{t(user?.role === "owner" ? "owner" : "operator")}</div>
            </div>
          </div>
          <div className="sidebar-actions">
            <button type="button" className="btn btn-ghost btn-sm" onClick={() => setLang(lang === "fa" ? "en" : "fa")}>
              {lang === "fa" ? "English" : "فارسی"}
            </button>
            <button type="button" className="btn btn-ghost btn-sm" onClick={logout}>
              {t("logout")}
            </button>
          </div>
          {isOwner ? null : <div className="muted small">{t("operator")}</div>}
        </div>
      </aside>
      <main className="main">
        <Outlet />
      </main>
    </div>
  );
}
