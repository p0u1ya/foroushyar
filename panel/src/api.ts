// Typed client for the Go core's owner API. The bearer token lives in
// localStorage; a 401 clears it and broadcasts `fy:unauthorized`.
import type { AgentEvent, AgentRunDetail, AgentSettings, Appointment, AuthResponse, CatalogInput, CatalogItem, Channel, Conversation, ConversationDetail, ConversationStatus, DiscountDecision, DiscountRequest, ImportResult, MeResponse, Message, ReportsOverview, RunSummary, SettingsResponse, Stage, TeamMember, Order, TelegramLinkResponse, TestNotificationResponse } from "./types";

const API_BASE = ((import.meta as { env?: Record<string, string> }).env?.VITE_API_BASE ?? "").replace(/\/$/, "");
const TOKEN_KEY = "fy_token";

export class ApiError extends Error {
  status: number;
  code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
  }
}

export function getToken(): string | null {
  try {
    return localStorage.getItem(TOKEN_KEY);
  } catch {
    return null;
  }
}

export function setToken(token: string | null): void {
  try {
    if (token) localStorage.setItem(TOKEN_KEY, token);
    else localStorage.removeItem(TOKEN_KEY);
  } catch {
    // storage unavailable
  }
}

export function apiUrl(path: string): string {
  return `${API_BASE}${path}`;
}

export function queryString(params: Record<string, string | number | boolean | undefined | null>): string {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === null || value === "" || value === false) continue;
    search.set(key, String(value));
  }
  const qs = search.toString();
  return qs ? `?${qs}` : "";
}

interface RequestOptions {
  method?: string;
  body?: unknown;
  formData?: FormData;
  auth?: boolean;
}

async function request<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const { method = "GET", body, formData, auth = true } = options;
  const headers: Record<string, string> = { Accept: "application/json" };
  if (auth) {
    const token = getToken();
    if (token) headers.Authorization = `Bearer ${token}`;
  }
  let payload: BodyInit | undefined;
  if (formData) {
    payload = formData;
  } else if (body !== undefined) {
    headers["Content-Type"] = "application/json";
    payload = JSON.stringify(body);
  }

  let res: Response;
  try {
    res = await fetch(apiUrl(path), { method, headers, body: payload });
  } catch {
    throw new ApiError(0, "network_error", "ارتباط با سرور برقرار نشد / Could not reach the server");
  }

  if (res.status === 204) return undefined as T;

  let data: unknown = null;
  const text = await res.text();
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = null;
    }
  }

  if (!res.ok) {
    const err = (data as { error?: { code?: string; message?: string } } | null)?.error;
    if (res.status === 401 && auth) {
      setToken(null);
      if (typeof window !== "undefined") window.dispatchEvent(new Event("fy:unauthorized"));
    }
    throw new ApiError(res.status, err?.code ?? "http_error", err?.message ?? `HTTP ${res.status}`);
  }
  return data as T;
}

export function errorMessage(err: unknown, fallback: string): string {
  if (err instanceof ApiError) return err.message || fallback;
  if (err instanceof Error) return err.message || fallback;
  return fallback;
}

export const api = {
  signup: (input: { business_name: string; name: string; email: string; password: string }) =>
    request<AuthResponse>("/api/auth/signup", { method: "POST", body: input, auth: false }),

  login: (email: string, password: string) =>
    request<AuthResponse>("/api/auth/login", { method: "POST", body: { email, password }, auth: false }),

  me: () => request<MeResponse>("/api/me"),

  listTeam: () => request<{ members: TeamMember[] }>("/api/team"),
  createMember: (input: { name: string; email: string; password: string; role: "owner" | "operator" }) =>
    request<TeamMember>("/api/team", { method: "POST", body: input }),

  listCatalog: (params: { q?: string; kind?: string; active?: string } = {}) =>
    request<{ items: CatalogItem[]; count: number }>(`/api/catalog${queryString(params)}`),
  createCatalogItem: (input: CatalogInput) => request<CatalogItem>("/api/catalog", { method: "POST", body: input }),
  updateCatalogItem: (id: string, input: CatalogInput) =>
    request<CatalogItem>(`/api/catalog/${encodeURIComponent(id)}`, { method: "PUT", body: input }),
  deleteCatalogItem: (id: string) => request<void>(`/api/catalog/${encodeURIComponent(id)}`, { method: "DELETE" }),
  importCatalog: (file: File) => {
    const formData = new FormData();
    formData.append("file", file);
    return request<ImportResult>("/api/catalog/import", { method: "POST", formData });
  },

  getSettings: () => request<SettingsResponse>("/api/settings"),
  updateSettings: (settings: AgentSettings) => request<AgentSettings>("/api/settings", { method: "PUT", body: settings }),
  createWebChannel: (name: string) => request<Channel>("/api/channels/web", { method: "POST", body: { name } }),
  connectTelegram: (name: string, bot_token: string) =>
    request<Channel>("/api/channels/telegram", { method: "POST", body: { name, bot_token } }),
  registerTelegramWebhook: (id: string) =>
    request<{ webhook_configured: boolean; webhook_url: string }>(`/api/channels/telegram/${encodeURIComponent(id)}/webhook`, { method: "POST" }),
  disableChannel: (id: string) => request<void>(`/api/channels/${encodeURIComponent(id)}`, { method: "DELETE" }),

  listConversations: (params: { q?: string; status?: string; stage?: string; limit?: number } = {}) =>
    request<{ conversations: Conversation[]; count: number }>(`/api/conversations${queryString(params)}`),
  getConversation: (id: string) => request<ConversationDetail>(`/api/conversations/${encodeURIComponent(id)}`),
  sendReply: (id: string, text: string) =>
    request<Message & { delivery_error?: string }>(`/api/conversations/${encodeURIComponent(id)}/messages`, {
      method: "POST",
      body: { text },
    }),
  updateConversation: (id: string, patch: { stage?: Stage; status?: ConversationStatus }) =>
    request<{ id: string; stage: Stage; status: ConversationStatus; summary: string }>(
      `/api/conversations/${encodeURIComponent(id)}`,
      { method: "PATCH", body: patch },
    ),

  listDiscountRequests: (status?: string) =>
    request<{ requests: DiscountRequest[]; count: number }>(`/api/discount-requests${queryString({ status })}`),
  approveDiscount: (id: string) =>
    request<DiscountDecision>(`/api/discount-requests/${encodeURIComponent(id)}/approve`, { method: "POST" }),
  rejectDiscount: (id: string) =>
    request<DiscountDecision>(`/api/discount-requests/${encodeURIComponent(id)}/reject`, { method: "POST" }),

  listOrders: (params: { status?: string; flagged?: string; conversation_id?: string; limit?: number } = {}) =>
    request<{ orders: Order[]; count: number }>(`/api/orders${queryString(params)}`),
  cancelOrder: (id: string) =>
    request<{ ok: boolean; order: Order }>(`/api/orders/${encodeURIComponent(id)}/cancel`, { method: "POST" }),
  fulfillOrder: (id: string) =>
    request<{ ok: boolean; order: Order }>(`/api/orders/${encodeURIComponent(id)}/fulfill`, { method: "POST" }),

  listAppointments: (params: { from?: string; to?: string; status?: string; conversation_id?: string; limit?: number } = {}) =>
    request<{ appointments: Appointment[]; count: number }>(`/api/appointments${queryString(params)}`),
  cancelAppointment: (id: string) =>
    request<{ ok: boolean; appointment: Appointment }>(`/api/appointments/${encodeURIComponent(id)}/cancel`, { method: "POST" }),
  completeAppointment: (id: string) =>
    request<{ ok: boolean; appointment: Appointment }>(`/api/appointments/${encodeURIComponent(id)}/complete`, { method: "POST" }),
  createTelegramLink: () => request<TelegramLinkResponse>("/api/settings/telegram-link", { method: "POST" }),
  unlinkTelegram: () => request<{ ok: boolean; telegram_linked: boolean }>("/api/settings/telegram-link", { method: "DELETE" }),
  testNotification: () => request<TestNotificationResponse>("/api/settings/notifications/test", { method: "POST" }),

  listAgentRuns: (params: { conversation_id?: string; limit?: number } = {}) =>
    request<{ runs: RunSummary[]; count: number }>(`/api/agent-runs${queryString(params)}`),
  getAgentRun: (id: string) => request<AgentRunDetail>(`/api/agent-runs/${encodeURIComponent(id)}`),
  listAgentLogs: (params: { conversation_id?: string; type?: string; limit?: number } = {}) =>
    request<{ events: AgentEvent[]; count: number }>(`/api/agent-logs${queryString(params)}`),

  reportsOverview: () => request<ReportsOverview>("/api/reports/overview"),
};
