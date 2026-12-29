-- ForoushYar initial schema. Every tenant-owned table carries business_id and
-- every repository/query filters by it. UUIDs are generated in the Go service.

CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE businesses (
    id         uuid PRIMARY KEY,
    name       text NOT NULL,
    slug       text NOT NULL UNIQUE,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE users (
    id            uuid PRIMARY KEY,
    business_id   uuid NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    email         text NOT NULL,
    name          text NOT NULL,
    role          text NOT NULL CHECK (role IN ('owner', 'operator')),
    password_hash text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX users_email_lower_uidx ON users (lower(email));
CREATE INDEX users_tenant_idx ON users (business_id);

CREATE TABLE agent_settings (
    business_id             uuid PRIMARY KEY REFERENCES businesses(id) ON DELETE CASCADE,
    tone                    text NOT NULL DEFAULT 'friendly',
    discount_cap_percent    integer NOT NULL DEFAULT 10 CHECK (discount_cap_percent BETWEEN 0 AND 100),
    working_hours           jsonb NOT NULL DEFAULT '{"sat":{"open":"10:00","close":"20:00"},"sun":{"open":"10:00","close":"20:00"},"mon":{"open":"10:00","close":"20:00"},"tue":{"open":"10:00","close":"20:00"},"wed":{"open":"10:00","close":"20:00"},"thu":{"open":"10:00","close":"18:00"},"fri":null}'::jsonb,
    delivery_policy         text NOT NULL DEFAULT '',
    canned_replies          jsonb NOT NULL DEFAULT '[]'::jsonb,
    follow_up_enabled       boolean NOT NULL DEFAULT true,
    follow_up_delay_hours   integer NOT NULL DEFAULT 24 CHECK (follow_up_delay_hours BETWEEN 1 AND 720),
    follow_up_max_attempts  integer NOT NULL DEFAULT 2 CHECK (follow_up_max_attempts BETWEEN 0 AND 10),
    follow_up_max_per_24h   integer NOT NULL DEFAULT 1 CHECK (follow_up_max_per_24h BETWEEN 0 AND 20),
    language                text NOT NULL DEFAULT 'fa',
    updated_at              timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE catalog_items (
    id               uuid PRIMARY KEY,
    business_id      uuid NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    kind             text NOT NULL CHECK (kind IN ('product', 'service')),
    name             text NOT NULL,
    description      text NOT NULL DEFAULT '',
    price_toman      bigint NOT NULL CHECK (price_toman >= 0),
    stock            integer CHECK (stock IS NULL OR stock >= 0),
    duration_minutes integer CHECK (duration_minutes IS NULL OR duration_minutes BETWEEN 5 AND 720),
    photo_url        text NOT NULL DEFAULT '',
    active           boolean NOT NULL DEFAULT true,
    embedding        vector(128) NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    CHECK (kind = 'service' OR stock IS NOT NULL),
    CHECK (kind = 'product' OR duration_minutes IS NOT NULL)
);
CREATE INDEX catalog_items_tenant_idx ON catalog_items (business_id, active);

CREATE TABLE channels (
    id             uuid PRIMARY KEY,
    business_id    uuid NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    type           text NOT NULL CHECK (type IN ('telegram', 'web', 'instagram')),
    name           text NOT NULL,
    status         text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    credentials    text NOT NULL DEFAULT '',
    public_key     text NOT NULL DEFAULT '',
    webhook_secret text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX channels_web_key_uidx ON channels(public_key) WHERE type = 'web' AND public_key <> '';
CREATE INDEX channels_tenant_idx ON channels(business_id);

CREATE TABLE contacts (
    id          uuid PRIMARY KEY,
    business_id uuid NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    channel_id  uuid NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    external_id text NOT NULL,
    name        text NOT NULL DEFAULT '',
    username    text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (business_id, channel_id, external_id)
);

CREATE TABLE conversations (
    id                  uuid PRIMARY KEY,
    business_id         uuid NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    contact_id          uuid NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
    channel_id          uuid NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    status              text NOT NULL DEFAULT 'bot' CHECK (status IN ('bot', 'human', 'closed')),
    stage               text NOT NULL DEFAULT 'new' CHECK (stage IN ('new', 'negotiating', 'order_placed', 'paid', 'lost')),
    summary             text NOT NULL DEFAULT '',
    follow_up_attempts  integer NOT NULL DEFAULT 0,
    last_follow_up_at   timestamptz,
    last_inbound_at     timestamptz,
    last_message_at     timestamptz NOT NULL DEFAULT now(),
    created_at          timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX conversations_open_contact_uidx ON conversations(contact_id) WHERE status <> 'closed';
CREATE INDEX conversations_tenant_idx ON conversations(business_id, status, last_message_at DESC);
CREATE INDEX conversations_stage_idx ON conversations(business_id, stage);

CREATE TABLE messages (
    id                  uuid PRIMARY KEY,
    seq                 bigserial UNIQUE NOT NULL,
    business_id         uuid NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    conversation_id     uuid NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    direction           text NOT NULL CHECK (direction IN ('inbound', 'outbound')),
    sender              text NOT NULL CHECK (sender IN ('customer', 'agent', 'human', 'system')),
    content             text NOT NULL,
    kind                text NOT NULL DEFAULT 'text' CHECK (kind IN ('text', 'voice', 'system')),
    external_message_id text,
    idempotency_key     text,
    delivery_status     text NOT NULL DEFAULT 'sent' CHECK (delivery_status IN ('pending', 'sent', 'failed')),
    meta                jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at          timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX messages_external_uidx ON messages(business_id, external_message_id) WHERE external_message_id IS NOT NULL;
CREATE UNIQUE INDEX messages_idem_uidx ON messages(business_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE INDEX messages_conv_idx ON messages(conversation_id, seq);

CREATE TABLE agent_runs (
    id                  uuid PRIMARY KEY,
    business_id         uuid NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    conversation_id     uuid NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    inbound_message_id  uuid NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    status              text NOT NULL DEFAULT 'processing' CHECK (status IN ('processing', 'completed', 'failed')),
    provider            text NOT NULL DEFAULT '',
    model               text NOT NULL DEFAULT '',
    reply_message_id    uuid REFERENCES messages(id) ON DELETE SET NULL,
    error               text NOT NULL DEFAULT '',
    attempts            integer NOT NULL DEFAULT 1,
    started_at          timestamptz NOT NULL DEFAULT now(),
    finished_at         timestamptz,
    UNIQUE (inbound_message_id)
);
CREATE INDEX agent_runs_tenant_idx ON agent_runs(business_id, started_at DESC);

CREATE TABLE agent_events (
    id              bigserial PRIMARY KEY,
    business_id     uuid NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    conversation_id uuid REFERENCES conversations(id) ON DELETE CASCADE,
    run_id          uuid REFERENCES agent_runs(id) ON DELETE CASCADE,
    type            text NOT NULL,
    tool_name       text NOT NULL DEFAULT '',
    payload         jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX agent_events_tenant_idx ON agent_events(business_id, created_at DESC);
CREATE INDEX agent_events_run_idx ON agent_events(run_id, id);

CREATE TABLE tool_invocations (
    id           uuid PRIMARY KEY,
    business_id  uuid NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    run_id       uuid NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,
    tool_name    text NOT NULL,
    request_hash text NOT NULL,
    result       jsonb NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (business_id, run_id, tool_name, request_hash)
);

CREATE TABLE carts (
    id              uuid PRIMARY KEY,
    business_id     uuid NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    conversation_id uuid NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    status          text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'converted', 'abandoned')),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX carts_one_open_uidx ON carts(conversation_id) WHERE status = 'open';

CREATE TABLE cart_items (
    id              uuid PRIMARY KEY,
    business_id     uuid NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    cart_id         uuid NOT NULL REFERENCES carts(id) ON DELETE CASCADE,
    catalog_item_id uuid NOT NULL REFERENCES catalog_items(id) ON DELETE RESTRICT,
    quantity        integer NOT NULL CHECK (quantity BETWEEN 1 AND 100),
    created_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (cart_id, catalog_item_id)
);

CREATE TABLE discount_requests (
    id                   uuid PRIMARY KEY,
    business_id          uuid NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    conversation_id      uuid NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    run_id               uuid REFERENCES agent_runs(id) ON DELETE SET NULL,
    requested_percent    integer NOT NULL CHECK (requested_percent BETWEEN 1 AND 100),
    reason               text NOT NULL DEFAULT '',
    status               text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected')),
    customer_safe_message text NOT NULL DEFAULT '',
    decided_by           uuid REFERENCES users(id) ON DELETE SET NULL,
    decided_at           timestamptz,
    applied_order_id     uuid,
    created_at           timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX discount_requests_tenant_idx ON discount_requests(business_id, status, created_at DESC);

CREATE TABLE orders (
    id                  uuid PRIMARY KEY,
    business_id         uuid NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    conversation_id     uuid NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    contact_id          uuid NOT NULL REFERENCES contacts(id) ON DELETE RESTRICT,
    cart_id             uuid NOT NULL REFERENCES carts(id) ON DELETE RESTRICT,
    status              text NOT NULL DEFAULT 'pending_payment' CHECK (status IN ('pending_payment', 'paid', 'fulfilled', 'cancelled')),
    subtotal_toman      bigint NOT NULL CHECK (subtotal_toman >= 0),
    discount_percent    integer NOT NULL DEFAULT 0 CHECK (discount_percent BETWEEN 0 AND 100),
    discount_toman      bigint NOT NULL DEFAULT 0 CHECK (discount_toman >= 0),
    total_toman         bigint NOT NULL CHECK (total_toman >= 0),
    discount_request_id uuid REFERENCES discount_requests(id) ON DELETE SET NULL,
    created_at          timestamptz NOT NULL DEFAULT now(),
    paid_at             timestamptz,
    UNIQUE (cart_id)
);
CREATE INDEX orders_tenant_idx ON orders(business_id, created_at DESC);

CREATE TABLE order_items (
    id               uuid PRIMARY KEY,
    business_id      uuid NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    order_id         uuid NOT NULL REFERENCES orders(id) ON DELETE CASCADE,
    catalog_item_id  uuid NOT NULL REFERENCES catalog_items(id) ON DELETE RESTRICT,
    name             text NOT NULL,
    quantity         integer NOT NULL CHECK (quantity > 0),
    unit_price_toman bigint NOT NULL CHECK (unit_price_toman >= 0),
    line_total_toman bigint NOT NULL CHECK (line_total_toman >= 0)
);
CREATE INDEX order_items_order_idx ON order_items(order_id);

CREATE TABLE appointments (
    id              uuid PRIMARY KEY,
    business_id     uuid NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    conversation_id uuid NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    contact_id      uuid NOT NULL REFERENCES contacts(id) ON DELETE RESTRICT,
    service_id      uuid NOT NULL REFERENCES catalog_items(id) ON DELETE RESTRICT,
    starts_at       timestamptz NOT NULL,
    ends_at         timestamptz NOT NULL,
    status          text NOT NULL DEFAULT 'booked' CHECK (status IN ('booked', 'cancelled', 'completed')),
    created_at      timestamptz NOT NULL DEFAULT now(),
    CHECK (ends_at > starts_at)
);
CREATE INDEX appointments_tenant_time_idx ON appointments(business_id, starts_at) WHERE status = 'booked';

CREATE TABLE payments (
    id            uuid PRIMARY KEY,
    business_id   uuid NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    order_id      uuid NOT NULL REFERENCES orders(id) ON DELETE CASCADE,
    provider      text NOT NULL,
    amount_toman  bigint NOT NULL CHECK (amount_toman >= 0),
    status        text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'paid', 'failed', 'cancelled')),
    authority     text NOT NULL DEFAULT '',
    reference     text NOT NULL DEFAULT '',
    payment_token text NOT NULL,
    payment_url   text NOT NULL DEFAULT '',
    test_mode     boolean NOT NULL DEFAULT false,
    created_at    timestamptz NOT NULL DEFAULT now(),
    paid_at       timestamptz
);
CREATE UNIQUE INDEX payments_token_uidx ON payments(payment_token);
CREATE UNIQUE INDEX payments_one_pending_uidx ON payments(order_id) WHERE status = 'pending';

CREATE TABLE follow_ups (
    id              uuid PRIMARY KEY,
    business_id     uuid NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    conversation_id uuid NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    message         text NOT NULL,
    sent_at         timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX follow_ups_tenant_idx ON follow_ups(business_id, conversation_id, sent_at DESC);
