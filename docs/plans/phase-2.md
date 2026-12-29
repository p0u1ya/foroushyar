# Phase 2 plan — retention and revenue

## Scope
1. **Cold-lead follow-up**: worker sweep finds conversations in `new`/`negotiating` with no inbound reply after the configured delay, respects working hours, max attempts and max messages per 24h, and records every follow-up in the timeline.
2. **Payments**: provider interface; test provider for local demos and a Zarinpal REST adapter configured only by env. Payment callbacks are verified server-side; paid orders move the kanban card to `paid`.
3. **Reports**: conversion rate, human-handoff rate, sales by channel, revenue and stage counts — all tenant-scoped.
4. **Channel abstraction**: Telegram, web chat, and a disabled-by-default Instagram official-API adapter placeholder behind the same interface.

## Acceptance
- Follow-up caps are unit-tested and enforced before enqueueing a nudge.
- Test payment completion is idempotent and updates the order/conversation in one transaction.
- Reports return zeroed, well-formed data for a fresh tenant and never include another tenant's rows.
