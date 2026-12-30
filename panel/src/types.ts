// Shared API types mirroring the Go core's JSON DTOs.

export type Role = "owner" | "operator";
export type Tone = "friendly" | "professional" | "playful";
export type ChannelType = "telegram" | "web" | "instagram";
export type ConversationStatus = "bot" | "human" | "closed";
export type Stage = "new" | "negotiating" | "order_placed" | "paid" | "lost";
export type Lang = "fa" | "en";

export interface User {
  id: string;
  name: string;
  email: string;
  role: Role;
}

export interface Business {
  id: string;
  name: string;
  slug: string;
}

export interface AuthResponse {
  token: string;
  user: User;
  business: Business;
}

export interface MeResponse {
  user: User;
  business: Business;
  today_jalali: string;
}

export interface TeamMember {
  id: string;
  name: string;
  email: string;
  role: Role;
  created_at: string;
}

export interface CatalogItem {
  id: string;
  kind: "product" | "service";
  name: string;
  description: string;
  price_toman: number;
  price_label: string;
  stock: number | null;
  in_stock: boolean;
  duration_minutes: number | null;
  photo_url: string;
  active: boolean;
  created_at: string;
  updated_at: string;
}

export interface CatalogInput {
  kind: "product" | "service";
  name: string;
  description: string;
  price_toman: number;
  stock: number | null;
  duration_minutes: number | null;
  photo_url: string;
  active: boolean;
}

export interface ImportRowError {
  row: number;
  message: string;
}

export interface ImportResult {
  imported: number;
  failed: number;
  errors: ImportRowError[];
}

export interface WorkingDay {
  open: string;
  close: string;
}

export type WorkingHours = Record<string, WorkingDay | null>;

export interface CannedReply {
  key: string;
  title: string;
  text: string;
}

export interface AgentSettings {
  tone: Tone;
  discount_cap_percent: number;
  working_hours: WorkingHours;
  delivery_policy: string;
  canned_replies: CannedReply[];
  follow_up_enabled: boolean;
  follow_up_delay_hours: number;
  follow_up_max_attempts: number;
  follow_up_max_per_24h: number;
  language: "fa" | "en";
  reminder_hours_before: number;
  reminder_text: string;
  owner_webhook_url: string;
  owner_telegram_chat_id: string;
  owner_telegram_linked: boolean;
  updated_at?: string;
}

export interface Channel {
  id: string;
  type: ChannelType;
  name: string;
  status: "active" | "disabled";
  public_key: string;
  bot_username?: string;
  webhook_configured: boolean;
  webhook_url?: string;
  created_at: string;
}

export interface SettingsResponse {
  settings: AgentSettings;
  channels: Channel[];
  public_base_url: string;
  payment_provider: string;
  telegram_webhook_base_configured: boolean;
}

export interface Contact {
  id: string;
  name: string;
  username: string;
  external_id: string;
}

export interface ChannelRef {
  id: string;
  type: ChannelType;
  name: string;
}

export interface Conversation {
  id: string;
  status: ConversationStatus;
  stage: Stage;
  summary: string;
  last_message_at: string;
  created_at: string;
  contact: Contact;
  channel: ChannelRef;
  last_message: string;
  last_sender: string;
  pending_discounts: number;
}

export interface Message {
  id: string;
  seq: number;
  direction: "inbound" | "outbound";
  sender: "customer" | "agent" | "human" | "system";
  content: string;
  kind: "text" | "voice" | "system";
  delivery_status: "pending" | "sent" | "failed";
  meta: Record<string, unknown> | null;
  created_at: string;
}

export interface DiscountRequest {
  id: string;
  conversation_id: string;
  contact_name?: string;
  requested_percent: number;
  reason: string;
  status: "pending" | "approved" | "rejected";
  customer_safe_message: string;
  created_at: string;
  decided_at: string | null;
  decided_by_name?: string;
}

export interface DiscountDecision {
  id: string;
  conversation_id: string;
  status: "approved" | "rejected";
  requested_percent: number;
  message_id: string;
  message: string;
  delivery_warning: string;
}

export interface CartLine {
  item_id: string;
  name: string;
  kind: string;
  quantity: number;
  unit_price_toman: number;
  unit_price_label: string;
  line_total_toman: number;
  line_total_label: string;
  stock: number | null;
  in_stock: boolean;
  active: boolean;
}

export interface Cart {
  cart_id?: string;
  items: CartLine[];
  item_count: number;
  subtotal_toman: number;
  subtotal_label: string;
  discount_percent: number;
  discount_toman: number;
  discount_label: string;
  total_toman: number;
  total_label: string;
  approved_discount: boolean;
}

export interface RunSummary {
  id: string;
  conversation_id: string;
  contact_name?: string;
  status: "processing" | "completed" | "failed";
  provider: string;
  model: string;
  error: string;
  attempts: number;
  started_at: string;
  finished_at: string | null;
  reply_message_id: string | null;
  inbound_preview: string;
}

export interface ConversationDetail {
  conversation: Conversation;
  messages: Message[];
  discount_requests: DiscountRequest[];
  runs: RunSummary[];
  cart: Cart;
  orders: Order[];
}

export type OrderStatus = "pending_payment" | "paid" | "fulfilled" | "cancelled";

export interface OrderItem {
  name: string;
  quantity: number;
  unit_price_toman: number;
  line_total_toman: number;
  line_total_label: string;
}

export interface Order {
  id: string;
  status: OrderStatus;
  conversation_id: string;
  contact_name: string;
  subtotal_toman: number;
  discount_percent: number;
  discount_toman: number;
  total_toman: number;
  total_label: string;
  recipient_name: string;
  recipient_phone: string;
  shipping_city: string;
  shipping_address: string;
  items: OrderItem[];
  flagged_for_review: boolean;
  review_reason: string;
  created_at: string;
  paid_at: string | null;
  expires_at: string | null;
  cancelled_at: string | null;
  fulfilled_at: string | null;
}

export interface AgentEvent {
  id: number;
  conversation_id?: string;
  contact_name?: string;
  run_id?: string;
  type: string;
  tool_name: string;
  payload: unknown;
  created_at: string;
}

export interface AgentRunDetail {
  run: RunSummary;
  events: AgentEvent[];
}

export interface ChannelSales {
  channel: string;
  conversations: number;
  paid_orders: number;
  revenue_toman: number;
  revenue_label: string;
  share_percent: number;
}

export interface ReportsOverview {
  total_conversations: number;
  by_stage: Record<Stage, number>;
  by_status: Record<ConversationStatus, number>;
  conversion_rate: number;
  paid_rate: number;
  handoff_rate: number;
  orders_total: number;
  orders_paid: number;
  revenue_toman: number;
  revenue_label: string;
  pending_discounts: number;
  follow_ups_30d: number;
  sales_by_channel: ChannelSales[];
}

export type AppointmentStatus = "booked" | "completed" | "cancelled";

export interface Appointment {
  id: string;
  status: AppointmentStatus;
  service_id: string;
  service_name: string;
  conversation_id: string;
  contact_name: string;
  starts_at: string;
  ends_at: string;
  date_iso: string;
  jalali_label: string;
  time_label: string;
  price_toman: number;
  price_label: string;
  reminder_sent_at: string | null;
  cancelled_at: string | null;
  completed_at: string | null;
  cancelled_by: string;
  created_at: string;
}

export interface TelegramLinkResponse {
  code: string;
  bot_username: string;
  deep_link: string;
  expires_note: string;
}

export interface TestNotificationResponse {
  ok: boolean;
  sent: string[];
  failed: Record<string, string>;
}
