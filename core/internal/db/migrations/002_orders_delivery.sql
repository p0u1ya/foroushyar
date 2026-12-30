-- Phase 5: delivery details, payment expiry and stock release.

-- Catalog items declare whether they need a shipping address. Products do by
-- default; services never do.
ALTER TABLE catalog_items ADD COLUMN requires_shipping boolean NOT NULL DEFAULT true;
UPDATE catalog_items SET requires_shipping = false WHERE kind = 'service';

-- Draft delivery details collected during the conversation, copied onto the
-- order when it is placed.
ALTER TABLE conversations
    ADD COLUMN delivery_name    text NOT NULL DEFAULT '',
    ADD COLUMN delivery_phone   text NOT NULL DEFAULT '',
    ADD COLUMN delivery_city    text NOT NULL DEFAULT '',
    ADD COLUMN delivery_address text NOT NULL DEFAULT '';

-- Orders snapshot the delivery details, carry a payment deadline, and can be
-- cancelled, fulfilled or flagged for manual review (money received after the
-- order expired and the stock could no longer be re-taken).
ALTER TABLE orders
    ADD COLUMN recipient_name      text NOT NULL DEFAULT '',
    ADD COLUMN recipient_phone     text NOT NULL DEFAULT '',
    ADD COLUMN shipping_city       text NOT NULL DEFAULT '',
    ADD COLUMN shipping_address    text NOT NULL DEFAULT '',
    ADD COLUMN expires_at          timestamptz,
    ADD COLUMN cancelled_at        timestamptz,
    ADD COLUMN fulfilled_at        timestamptz,
    ADD COLUMN flagged_for_review  boolean NOT NULL DEFAULT false,
    ADD COLUMN review_reason       text NOT NULL DEFAULT '';

-- The expiry sweeper looks for pending orders past their deadline.
CREATE INDEX orders_pending_expiry_idx ON orders(expires_at) WHERE status = 'pending_payment';
