-- Phase 6: appointments management, reminders and owner notifications.

ALTER TABLE appointments
    ADD COLUMN reminder_sent_at timestamptz,
    ADD COLUMN cancelled_at     timestamptz,
    ADD COLUMN completed_at     timestamptz,
    ADD COLUMN cancelled_by     text NOT NULL DEFAULT '';

CREATE INDEX appointments_tenant_status_idx ON appointments(business_id, status, starts_at);

ALTER TABLE agent_settings
    ADD COLUMN reminder_hours_before   integer NOT NULL DEFAULT 24 CHECK (reminder_hours_before BETWEEN 0 AND 168),
    ADD COLUMN reminder_text           text NOT NULL DEFAULT '',
    ADD COLUMN owner_telegram_chat_id  text NOT NULL DEFAULT '',
    ADD COLUMN owner_link_code         text NOT NULL DEFAULT '',
    ADD COLUMN owner_webhook_url       text NOT NULL DEFAULT '';

-- Every owner notification attempt is recorded once per dedupe key, so a
-- retried tool call or a replayed webhook never notifies the owner twice.
CREATE TABLE owner_notifications (
    id          uuid PRIMARY KEY,
    business_id uuid NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    kind        text NOT NULL,
    dedupe_key  text NOT NULL,
    payload     jsonb NOT NULL DEFAULT '{}'::jsonb,
    status      text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sent', 'failed', 'throttled')),
    error       text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    sent_at     timestamptz,
    UNIQUE (business_id, dedupe_key)
);
CREATE INDEX owner_notifications_tenant_idx ON owner_notifications(business_id, created_at DESC);
