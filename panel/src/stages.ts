import type { ChannelType, ConversationStatus, Stage } from "./types";

export const STAGES: Stage[] = ["new", "negotiating", "order_placed", "paid", "lost"];
export const STATUSES: ConversationStatus[] = ["bot", "human", "closed"];

export const STAGE_KEY: Record<Stage, string> = {
  new: "stage_new",
  negotiating: "stage_negotiating",
  order_placed: "stage_order_placed",
  paid: "stage_paid",
  lost: "stage_lost",
};

export const STATUS_KEY: Record<ConversationStatus, string> = {
  bot: "status_bot",
  human: "status_human",
  closed: "status_closed",
};

export const CHANNEL_KEY: Record<ChannelType, string> = {
  web: "channel_web",
  telegram: "channel_telegram",
  instagram: "channel_instagram",
};

export const SENDER_KEY: Record<string, string> = {
  customer: "sender_customer",
  agent: "sender_agent",
  human: "sender_human",
  system: "sender_system",
};

export const WEEKDAYS: { key: string; fa: string; en: string }[] = [
  { key: "sat", fa: "شنبه", en: "Sat" },
  { key: "sun", fa: "یکشنبه", en: "Sun" },
  { key: "mon", fa: "دوشنبه", en: "Mon" },
  { key: "tue", fa: "سه‌شنبه", en: "Tue" },
  { key: "wed", fa: "چهارشنبه", en: "Wed" },
  { key: "thu", fa: "پنجشنبه", en: "Thu" },
  { key: "fri", fa: "جمعه", en: "Fri" },
];

export function stageKey(stage: string): string {
  return STAGE_KEY[stage as Stage] ?? stage;
}

export function statusKey(status: string): string {
  return STATUS_KEY[status as ConversationStatus] ?? status;
}

export function channelKey(channel: string): string {
  return CHANNEL_KEY[channel as ChannelType] ?? channel;
}

export function senderKey(sender: string): string {
  return SENDER_KEY[sender] ?? sender;
}

export function isStage(value: string): value is Stage {
  return (STAGES as string[]).includes(value);
}
