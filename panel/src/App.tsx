import { Navigate, Outlet, Route, Routes } from "react-router-dom";
import { useAuth } from "./auth";
import Layout from "./components/Layout";
import { Spinner } from "./ui";
import Login from "./pages/Login";
import Dashboard from "./pages/Dashboard";
import Inbox from "./pages/Inbox";
import Kanban from "./pages/Kanban";
import Catalog from "./pages/Catalog";
import Orders from "./pages/Orders";
import Appointments from "./pages/Appointments";
import AgentLogs from "./pages/AgentLogs";
import LiveWorkflowPage from "./pages/LiveWorkflow";
import Settings from "./pages/Settings";

function Protected() {
  const { ready, user } = useAuth();
  if (!ready) {
    return (
      <div className="boot">
        <Spinner label="…" />
      </div>
    );
  }
  if (!user) return <Navigate to="/login" replace />;
  return <Outlet />;
}

export default function App() {
  return (
    <Routes>
      <Route path="/login" element={<Login />} />
      <Route element={<Protected />}>
        <Route element={<Layout />}>
          <Route index element={<Dashboard />} />
          <Route path="inbox" element={<Inbox />} />
          <Route path="kanban" element={<Kanban />} />
          <Route path="orders" element={<Orders />} />
          <Route path="appointments" element={<Appointments />} />
          <Route path="catalog" element={<Catalog />} />
          <Route path="logs" element={<AgentLogs />} />
          <Route path="settings" element={<Settings />} />
        </Route>
        <Route path="logs/live" element={<LiveWorkflowPage />} />
      </Route>
      <Route path="*" element={<Navigate to="/" replace />} />
    </Routes>
  );
}
