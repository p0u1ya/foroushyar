# Phase 1 plan — sellable MVP

## Scope
1. **Core foundation**: Go 1.21+ service, config from env, PostgreSQL schema with tenant-owned rows, Redis-backed queue, structured logs, Prometheus metrics, health/readiness.
2. **Auth**: business signup, login, owner/operator roles, bcrypt passwords, HMAC-SHA256 access tokens, scoped tool tokens.
3. **Catalog**: products/services CRUD, CSV import, deterministic local embeddings + pgvector retrieval.
4. **Channels**: per-tenant Telegram bot (encrypted token, webhook secret) and embeddable web chat; channel interface for future Instagram.
5. **Agent**: Python FastAPI service with an OpenAI-compatible provider and a deterministic Persian/Finglish provider for offline demos, tests and evals. Tool calling only through authenticated, rate-limited, logged core endpoints. Guardrails for prices, discounts, stock, slots and payment links.
6. **Commerce**: carts, orders, test-mode payment links, Jalali appointment availability/booking, discount requests with owner approval, human handoff.
7. **Owner panel**: React RTL Persian UI (Vazirmatn), inbox, sales kanban, catalog, agent logs, settings/channels.
8. **Verification**: Go unit tests + DB-backed integration tests, Python unit/integration tests, panel tests/build.

## Acceptance
- A web-chat visitor can ask for a product, receive a DB-priced answer, add to cart, get an order and test payment link.
- A service can be checked and booked in a Jalali slot; double-booking is rejected.
- An above-cap discount creates a pending request; the customer is never told the percentage until an owner approves it.
- Every conversation is isolated by `business_id`; cross-tenant access tests pass.
