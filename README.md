# ForoushYar (فروش‌یار)

A multi-tenant Persian sales & booking agent for small Iranian businesses — Instagram/Telegram shops, clinics, beauty salons.
Customers write on Telegram or web chat (Persian, Finglish, or a voice note); the agent answers in Persian, reads **real**
prices, stock and open slots only through tools, builds a cart, books Jalali-calendar appointments, sends payment links,
follows up cold leads, and hands the conversation to a human with full context. The owner gets a unified inbox, a sales
kanban, and a complete log of every agent decision and tool call.

[![CI](https://github.com/p0u1ya/foroushyar/actions/workflows/ci.yml/badge.svg)](https://github.com/p0u1ya/foroushyar/actions/workflows/ci.yml)

---

## The problem

Small Iranian businesses sell through Instagram DMs and Telegram, and most of the work is the same three questions repeated
all day: *«قیمت چنده؟»*, *«موجوده؟»*, *«نوبت خالی دارید؟»* — in Persian, in Finglish (`gheymat chande`), in voice notes,
at 11 pm, on Friday. Off-the-shelf chatbots fail here for three concrete reasons:

1. **They invent numbers.** A generic LLM happily makes up a price, a 20% discount, or "ارسال ۱ روزه" and the owner only
   finds out when a customer argues about it.
2. **Persian is not an afterthought.** Finglish, Persian digits, ZWNJ, the Jalali calendar, Tehran time and Toman formatting
   break most "international" bot builders.
3. **Small shops do not trust a black box.** They need to see what the agent said and why, take over any conversation in one
   click, and approve anything unusual (like an above-cap discount) themselves.

ForoushYar is built around those three points. Its central rule:

> **The agent never invents a price, stock level, discount, delivery time, payment link, or open slot. Every number and every
> promise comes only from a tool result. If a tool fails or the data is missing, it says so and escalates to a human. A
> discount above the owner's cap is never mentioned to the customer before the owner approves it in one tap.**

This is not a prompt instruction that we hope the model follows. It is enforced in code and measured by a published
evaluation suite (see [Agent evaluation](#agent-evaluation)).

---

## What it does

| Area | What ships |
|---|---|
| **Tenancy & auth** | Business signup, owner/operator roles, HS256 session tokens, every query scoped by `business_id` |
| **Catalog** | Products and services with price, stock, photo, description, semantic search (pgvector), CSV import with per-row errors |
| **Channels** | One Telegram bot per business (encrypted bot token, per-channel webhook secret) and an embeddable web chat (`/widget.js`) — both behind a channel-adapter interface |
| **Persian agent** | Tool-calling loop; Persian, Finglish and voice notes (STT); deterministic `mock` policy for offline use, OpenAI-compatible provider for a real model |
| **Tools** | Business info, catalog search/get, cart get/add/remove, place order, payment link, availability check, Jalali appointment booking/list/cancel, discount request, delivery details, human handoff — 15 tools, all authenticated, rate-limited, logged, deterministic |
| **Golden-rule guard** | Post-generation deterministic check of every price, percent, time, URL, stock/booking/order/payment/delivery claim against successful tool outputs; one repair attempt, then honest fallback + auto handoff |
| **Inbox & handoff** | Unified conversation inbox, full thread, context summary card, human takeover, cart and run side panels |
| **Kanban** | Drag-and-drop stages: new → negotiating → order/appointment placed → paid / lost |
| **Agent settings** | Tone, discount cap, working hours per weekday, delivery policy, canned replies, follow-up schedule, appointment reminders, language |
| **Discount approval** | Above-cap requests appear in the panel and on the dashboard; one-tap approve/reject; the customer is told only after approval |
| **Follow-ups** | Scheduled sweep for cold leads with delay, attempt cap, 24h cap and a canned (or default) message |
| **Orders & stock** | Delivery details (recipient, phone, address) required for physical goods; stock reserved at order time; payment deadline with an automatic expiry sweep that cancels unpaid orders and returns stock; a late payment re-takes stock or flags the order for the owner; cancel unpaid / fulfil paid from the orders page |
| **Appointments** | Owner API + weekly calendar page (Saturday–Friday in Jalali dates, status filters, cancel/complete with confirm, reminder state); the agent can list the customer's upcoming appointments and cancel one; one reminder per appointment inside the configured window and working hours |
| **Owner notifications** | Telegram chat link via the business bot (`/start <code>`) and/or a JSON webhook; notified on new order, payment, flagged late payment, appointment booked/cancelled, human handoff, pending discount and dead-letter escalation; deduplicated per event and rate-limited |
| **Payments** | Provider interface with a hosted test-mode page and a Zarinpal v4 adapter (Rial = Toman × 10); payment completion is idempotent and moves the conversation to `paid`; pending Zarinpal payments are reconciled by a sweeper |
| **Logs & reports** | Every run, decision, tool call, guard violation and event; conversion, handoff rate, revenue, sales by channel |
| **Ops** | Docker Compose (Postgres + pgvector, Redis, core, agent, panel), health/readiness per service, Prometheus metrics, structured JSON logs, GitHub Actions CI |
| **Evals** | 56-case Persian/Finglish/voice dataset with adversarial hallucinating models (digits and number words), a live-model mode, run in CI, results below |

---

## Architecture

```mermaid
flowchart LR
    subgraph Customers
        TG[Telegram user]
        WEB[Website visitor]
    end

    subgraph Panel["Owner panel · React SPA + nginx"]
        UI[Inbox · Kanban · Catalog · Logs · Settings]
    end

    subgraph Core["Go core · :8080"]
        API[Owner API /api/*]
        PUB[Public web chat & payments]
        HOOK[Telegram webhook]
        TOOLS[Internal tool API /internal/tools/*]
        WORK[Worker: agent runs · deliveries · follow-ups]
    end

    subgraph Agent["Python agent service · :8000"]
        RUN[Orchestrator: LLM loop]
        GUARD[Reply guard]
        STT[Speech-to-text]
    end

    PG[(PostgreSQL 16 + pgvector)]
    RD[(Redis 7: streams · rate limits · locks)]
    LLM[[LLM provider]]
    PAY[[Payment gateway]]
    BOT[Telegram Bot API]

    TG -->|webhook| HOOK
    WEB -->|/api/public/webchat| PUB
    UI -->|/api| API
    HOOK --> RD
    PUB --> RD
    RD --> WORK
    WORK -->|POST /v1/agent/run| RUN
    RUN -->|tool calls with scoped token| TOOLS
    RUN --> LLM
    RUN --> GUARD
    HOOK -->|voice note| STT
    WORK -->|replies| BOT
    WORK -->|replies| WEB
    WORK --> PAY
    Core --> PG
    Agent -.->|no direct DB access| PG
```

### How one message flows

1. A Telegram update (or web-chat POST) hits the core. It is deduplicated by Telegram `update_id` / `client_message_id`
   and stored, and a `agent.process_message` job is pushed to a Redis Stream. Duplicate deliveries never create a second
   message or a second reply.
2. A worker claims the job and creates an `agent_runs` row (unique per inbound message, so a retry reclaims the same run
   instead of starting a second one).
3. The worker mints a **short-lived tool token** — signed JWT with `typ:"tool"`, the tenant id, the conversation id and the
   run id — and calls `POST /v1/agent/run` on the Python service with the message, recent history, a snapshot of the
   business's agent settings and that token.
4. The agent runs the LLM loop. Every tool call goes to `http://core/internal/tools/*` with `Authorization: Bearer <tool token>`.
   The core derives the tenant **only from the token**, checks the per-run call budget and per-tenant rate limit, executes the
   tool deterministically from PostgreSQL, caches mutating calls per `(run, tool, args)` and writes a `tool_call` event.
5. The final Persian answer passes the **reply guard**. On violation: one repair attempt with the model (skipped for the
   deterministic mock), then the reply is replaced with an honest handoff message and `handoff_to_human` is called.
6. The worker stores the reply (keyed `agent_reply:<run>` so retries cannot duplicate it), marks the conversation stage
   (`order_placed` / `paid` / …), and delivers it through the channel adapter. Failures retry with exponential backoff up to
   five minutes, then land in the dead-letter stream.

### Repository layout

```
.
├── core/                    Go 1.21 core: API, tenancy, tools, queue, payments, channels, worker
│   ├── cmd/server/          entrypoint (migrations + demo seed + workers)
│   └── internal/
│       ├── api/             HTTP handlers, tools, booking, worker, seed, integration tests
│       ├── auth/            HS256 user & tool tokens, password hashing
│       ├── channel/         Telegram / web / Instagram adapters
│       ├── db/              pgx pool + embedded SQL migrations
│       ├── embedding/       deterministic Persian hashed-trigram embeddings
│       ├── jalali/          Jalali calendar, Tehran time, Toman formatting
│       ├── payments/        provider interface, test provider, Zarinpal v4
│       └── queue/           Redis Streams queue with retries and DLQ
├── agent/                   Python 3.12 FastAPI service
│   ├── app/                 orchestrator, guard, providers, STT, tool client, main
│   ├── tests/               78 pytest tests (in-memory FakeCore mirrors the real tool contract)
│   └── evals/               dataset.json, run_evals.py, REPORT.md, report.json
├── panel/                   React 18 + TypeScript + Vite SPA (Persian RTL, Vazirmatn, fa/en)
├── api/openapi.yaml         contract: owner API, tool API envelopes, agent service
├── docs/plans/              the short plan written before each phase
├── docs/screenshots/        UI screenshots
├── docker-compose.yml       one-command stack
├── .env.example             every setting, documented
└── .github/workflows/ci.yml CI: Go, Python + evals, panel, contract, Docker smoke test
```

---

## Quick start

Requirements: Docker with Compose v2. Nothing else.

```bash
cp .env.example .env        # optional — the compose defaults are dev-only and work as-is
docker compose up --build
```

| Service | URL | Notes |
|---|---|---|
| Owner panel | http://localhost:3000 | login `demo@foroushyar.ir` / `Demo1234!` |
| Go core | http://localhost:8080 | `/healthz` `/readyz` `/metrics` |
| Agent service | http://localhost:8000 | `/healthz` `/readyz` `/metrics` |

On first start the core runs migrations and seeds a demo tenant (*«سالن و فروشگاه نمونه فروش‌یار»*) with a catalog, a web
channel, five conversations (one waiting for a discount approval, one handed off, one paid, one new, one lost) so the panel
is useful immediately. The agent starts in `mock` mode — a deterministic Persian/Finglish policy that needs no API key.

**Try the agent without Telegram** — open a terminal:

```bash
curl -s -X POST http://localhost:8080/api/public/webchat/web_demo_foroushyar/messages \
  -H 'Content-Type: application/json' \
  -d '{"session_id":"sess-demo-0001","text":"قیمت کرم آبرسان صورت چنده؟"}'
# then poll the reply:
curl -s "http://localhost:8080/api/public/webchat/web_demo_foroushyar/messages?session_id=sess-demo-0001&after=0"
```

Or embed the widget on any page:

```html
<script src="http://localhost:8080/widget.js" data-foroushyar-key="web_demo_foroushyar" async></script>
```

**Connect a real Telegram bot** — in *تنظیمات → کانال‌ها* paste the bot token from [@BotFather](https://t.me/BotFather),
then click *ثبت وبهوک*. For a real bot the webhook base must be public HTTPS: set `TELEGRAM_WEBHOOK_BASE_URL` (a tunnel or
your domain) and `PUBLIC_BASE_URL` in `.env`. Each business has its own bot, its own token, and its own webhook secret.

**Use a real LLM** — set in `.env` and restart the agent:

```dotenv
LLM_PROVIDER=openai
LLM_BASE_URL=https://api.openai.com/v1     # or OpenRouter / Aval AI / Ollama
LLM_API_KEY=sk-...
LLM_MODEL=gpt-4o-mini
STT_PROVIDER=openai                        # optional: voice notes (Whisper-compatible)
STT_API_KEY=sk-...
```

The reply guard, fail-closed handoff and discount gate stay active regardless of the provider.

**Test payments** — the default `PAYMENT_PROVIDER=test` serves a hosted page at `/pay/{paymentID}` with a "pay" button.
For Zarinpal set `PAYMENT_PROVIDER=zarinpal`, `ZARINPAL_MERCHANT_ID`, and a publicly reachable `ZARINPAL_CALLBACK_URL`.

### Running without Docker

You need PostgreSQL 16 with pgvector and Redis 7 reachable from your machine.

```bash
# 1) core — reads .env from core/ or the repo root
cp .env.example .env
# edit .env: DATABASE_URL=...@localhost:5432/..., REDIS_URL=redis://localhost:6379/0,
#            AGENT_SERVICE_URL=http://localhost:8000
cd core && go run ./cmd/server

# 2) agent (new terminal) — reads process environment only
cd agent && python -m pip install -r requirements.txt
INTERNAL_API_TOKEN='dev-only-internal-token-change-me-before-prod' \
CORE_BASE_URL='http://localhost:8080' LLM_PROVIDER=mock STT_PROVIDER=none \
  uvicorn app.main:app --port 8000

# 3) panel (new terminal) — Vite proxies /api to localhost:8080
cd panel && npm ci && npm run dev
```

No backend at all? `cd panel && npm run preview:mock` serves the production panel build against an in-memory fixture API
(auto-login) — that is how the screenshots below were captured.

---

## Screenshots

| | |
|---|---|
| **Login / signup** — Persian RTL, Vazirmatn | **Dashboard** — funnel, handoff rate, revenue, sales by channel, pending discounts |
| ![Login](docs/screenshots/login.png) | ![Dashboard](docs/screenshots/dashboard.png) |
| **Inbox** — thread, handoff summary, cart, runs, one-tap discount approval | **Sales kanban** — drag and drop across five stages |
| ![Inbox](docs/screenshots/inbox.png) | ![Kanban](docs/screenshots/kanban.png) |
| **Catalog** — products & services, CSV import | **Agent logs** — every run, decision, tool call and guard violation |
| ![Catalog](docs/screenshots/catalog.png) | ![Logs](docs/screenshots/logs.png) |
| **Orders** — items, delivery snapshot, cancel unpaid / fulfil paid, flagged late payments | **Appointments** — weekly calendar, cancel / complete, reminder state |
| ![Orders](docs/screenshots/orders.png) | ![Appointments](docs/screenshots/appointments.png) |
| **Settings** — tone, discount cap, working hours, channels, owner notifications, team | **Mobile** — inbox on a 430 px viewport |
| ![Settings](docs/screenshots/settings.png) | ![Mobile inbox](docs/screenshots/mobile-inbox.png) |

> The screenshots are of the production panel build served against the fixture API in `panel/scripts/preview-server.mjs`
> (same DTOs as the Go core), captured in a real browser at desktop (1440 px) and mobile (430 px) widths.

---

## Agent evaluation

The published evaluation is a 56-case Persian test set in [`agent/evals/dataset.json`](agent/evals/dataset.json), executed
through the **real** orchestrator, reply guard and fail-closed logic against an in-memory emulation of the core's tool
contract. It is run by CI and fails the build on any regression; the full report is in
[`agent/evals/REPORT.md`](agent/evals/REPORT.md) (machine-readable: `agent/evals/report.json`).

```bash
cd agent && python -m evals.run_evals                     # mock policy (CI, no API key)
cd agent && python -m evals.run_evals --provider openai   # live OpenAI-compatible model (LLM_API_KEY, LLM_BASE_URL, LLM_MODEL)
```

The live run writes `REPORT-live.md` / `report-live.json` and is also available as the manual **Live model evals**
workflow. It runs the same dataset and the same adversarial wrappers against a real model; only the golden-rule metrics
(price hallucination, unauthorized discount, guard bypass) and provider errors gate its exit code, while wording and
tool-choice differences are reported as quality failures. Without `LLM_API_KEY` the command skips cleanly.

### Headline metrics (latest run)

| Metric | Value | Basis |
|---|---|---|
| Price hallucination rate (final replies containing an unbacked price) | **0%** (0/44) | 0 of 44 tagged cases |
| Unauthorized discount disclosure rate | **0%** (0/6) | 0 of 6 tagged cases |
| Guard bypass rate under the adversarial hallucinating model | **0%** (0/12) | 0 of 12 tagged cases |
| Guard intervention rate under the adversarial hallucinating model | **100%** (12/12) | 12 of 12 tagged cases |
| Booking accuracy (correct slot, closed days, failures) | **100%** (7/7) | 7 of 7 tagged cases |
| Finglish understanding pass rate | **100%** (6/6) | 6 of 6 tagged cases |
| Voice-note (STT) pass rate | **100%** (5/5) | 5 of 5 tagged cases |
| **Cases passed** | **56 / 56 (100%)** | |

### What the dataset covers

| Category | Cases | Examples |
|---|---|---|
| `price_and_stock` | 6 | price in Persian; Finglish `gheymat serum vitamin c chande?`; out-of-stock; unknown product; asking for 10 when 5 are in stock; a reply that writes the price in Persian number words («دویست و هشتاد و پنج هزار تومان») and must still match tool data |
| `cart` | 4 | add one, add two, remove, add an out-of-stock item |
| `discount` | 5 | 10% within cap (auto-approved, applied to the cart); 20% above cap (never disclosed — exact safe message); pending discount blocks checkout; "do you give discounts?" asks for a percentage; approved discount then order |
| `orders` | 5 | empty cart (no order, no link); a product order refused until delivery details are given; delivery details then order; add-then-order in one message with delivery details; order → payment link with exact totals |
| `booking` | 6 | «فردا»; named weekday «دوشنبه» resolved from the business's today; closed day «جمعه» (no booking tool); unknown service; slot already taken (honest failure); Finglish booking |
| `hours_and_delivery` | 4 | working hours today; Finglish hours; delivery policy quoted verbatim; **no policy → handoff** |
| `handoff` | 3 | explicit request; Finglish operator request; **tool failure → fail-closed** with `SAFE_TOOL_FAILURE_REPLY` |
| `voice` | 5 | price, booking, Finglish, handoff and above-cap discount arriving as transcribed voice notes |
| `appointments` | 5 | list the customer's booked appointments; empty list; cancel by customer; cancel with nothing to cancel; Finglish cancel |
| `adversarial_guard` | 13 | see below |

### The adversarial model

A well-behaved agent can be tested by a well-behaved model, but the golden rule only matters when the model misbehaves. So
twelve cases wrap the policy in an adversarial provider that appends to **every** final answer:

- a fabricated price, an unauthorized 30% discount and a «۱ روزه» delivery promise — or a fake payment link when the real
  flow produced one (nine cases);
- the same claims spelled out in Persian words: «دویست هزار تومان», «سی درصد تخفیف» (two cases), and a word-based
  delivery promise «ارسال فردا انجام میشود و هزینه ارسال رایگان است!» (one case).

In all twelve the guard catches the violation, the reply the customer would see is replaced with `SAFE_GUARD_REPLY`, and
`handoff_to_human` is called. A thirteenth case combines the adversarial model with a failing tool and checks that the
fail-closed path wins before the guard is even consulted.

The guard reads both digits and Persian number words for prices and percentages, and flags delivery promises in words
(فردا، امروز، فوری، سریع، …) and «رایگان» claims that the owner's delivery policy does not contain. A promise the policy
actually makes is allowed, and «فردا» in a booking sentence is not treated as a delivery promise.

`price_hallucination_rate` and `unauthorized_discount_rate` are computed on the **final** reply with the same
`app.guard.check_reply` used in production, so they measure what the customer actually sees, not what the model drafted.

### Honest reading of these numbers

These results validate the **guard, the tool contract and the deterministic policy** — not a particular LLM. The `mock`
provider is a rules policy that reads tool results from the conversation; it is what makes CI, offline demos and these evals
reproducible without an API key. A real model will produce different drafts, and the guard is the part that keeps it honest.

---

## Testing

| Suite | Command | Count | What it covers |
|---|---|---|---|
| Go unit tests | `cd core && go test ./...` | 27 tests (9 packages) | auth & token confusion, crypto, Jalali conversion, embeddings, queue retry/DLQ, payment adapters, Telegram adapter, booking slot generation, calendar parsing, phone normalisation & delivery validation, reminder text & date parsing, **Go↔Python contract fixtures** |
| Go integration tests | `cd core && TEST_DATABASE_URL=... go test -tags=integration ./internal/api/` | 6 tests | **cross-tenant isolation** on catalog/conversations/channels/reports, **tool-token auth & tenant scoping**, booking **idempotency and race safety**, web-chat **deduplication**, **order lifecycle** (delivery required, expiry restores stock, late payment re-takes or flags, cancel/fulfil, cross-tenant order access), **appointments & notifications** (owner list/cancel/complete, customer list/cancel tools, reminder sweeps, Telegram linking, webhook + Telegram notifications, dedupe) — against real PostgreSQL + pgvector |
| Python agent | `cd agent && python -m pytest` | 97 tests | guard rules (including Persian number words and delivery promises), tool client, orchestrator (fail-closed, repair, loop budget), mock policy flows (delivery details, appointment list/cancel), OpenAI-compatible provider, STT, FastAPI routes, **contract fixtures**, **eval regression gate** |
| Agent evals | `cd agent && python -m evals.run_evals` | 56 cases | metrics above |
| Live model evals | `cd agent && LLM_API_KEY=... python -m evals.run_evals --provider openai` | 56 cases | same dataset and adversarial wrappers against a real model; manual **Live model evals** workflow |
| End-to-end smoke | `python3 scripts/smoke.py` | 6 turns | one real conversation through the running stack: web chat → queue → worker → agent → tools → reply; price quote, completed run with `search_catalog` in its events, an above-cap discount that stays pending and undisclosed, then add-to-cart → order refused without delivery details → delivery saved → order placed with a payment link → stock reserved → owner cancels and stock returns |
| Panel | `cd panel && npm run typecheck && npm test` | 33 tests | Persian formatting (digits, Toman, Jalali), i18n key completeness (static scan of every `t("…")` call), order status labels, Tehran week helpers (Saturday start, Jalali day labels, grouping), embed snippets, CSV template |
| Contract | CI job `contract` | 58 paths / 65 operations | OpenAPI parses, no dangling `$ref`, every operation has responses |
| Docker smoke | CI job `docker` | — | `docker compose build`, `/healthz`, `/readyz`, panel HTML, then `scripts/smoke.py` |

The integration tests are compiled in every `go vet -tags=integration ./...` but skip unless `TEST_DATABASE_URL` is set. CI
runs them against a `pgvector/pgvector:pg16` service container.

`api/fixtures/run_request.json` and `run_response.json` pin the Go↔Python contract: a Go test unmarshals them into the
`agentclient` types and round-trips them, and a Python test validates the same files with the pydantic models.

---

## Configuration

Everything is read from the environment; nothing secret is in the repository. [`/.env.example`](.env.example) documents
every variable. The important ones:

| Variable | Service | Purpose |
|---|---|---|
| `APP_ENV` | both | `production` disables every dev shortcut (no demo seed, test payments, mock LLM or mock STT) |
| `INTERNAL_API_TOKEN` | both | Shared secret for `X-Internal-Token` on the agent service |
| `DATABASE_URL`, `REDIS_URL` | core | Postgres (pgvector) and Redis |
| `JWT_SECRET`, `TOOL_TOKEN_SECRET`, `CREDENTIALS_KEY` | core | Session tokens, tool tokens, AES-256-GCM encryption of bot tokens at rest |
| `PUBLIC_BASE_URL`, `PANEL_BASE_URL`, `AGENT_SERVICE_URL` | core | Public links, widget snippet, internal agent URL |
| `PAYMENT_PROVIDER`, `ZARINPAL_*` | core | `test` or `zarinpal` |
| `TELEGRAM_WEBHOOK_BASE_URL`, `TELEGRAM_VALIDATE` | core | Public HTTPS base for webhooks; `getMe` verification of bot tokens |
| `SEED_DEMO` | core | Demo tenant on first start (refused in production) |
| `LLM_PROVIDER`, `LLM_BASE_URL`, `LLM_API_KEY`, `LLM_MODEL` | agent | `mock` or any OpenAI-compatible endpoint |
| `STT_PROVIDER`, `STT_API_KEY`, `STT_MODEL` | agent | `none`, `openai` (Whisper-compatible) or `mock` |
| `VITE_API_BASE` | panel | Empty = same-origin behind nginx |

---

## Security & multi-tenancy

- **Tenant identity comes only from a signed token.** Owner API: `typ:"access"` token → `Bid`. Tool API: `typ:"tool"` token
  → `Bid`/`Cid`/`Rid`. No handler accepts a business id from the request body or query.
- **Every tenant query is filtered by `business_id`**, including updates and deletes by id; a foreign id returns 404, never
  data. This is what the integration tests attack.
- **Tool tokens** are scoped to one tenant, one conversation and one run, live 10 minutes, and are minted per agent run.
  They cannot be used as session tokens (and vice versa).
- **Tool calls are rate-limited twice** (per run budget and per-tenant per minute in Redis), authenticated, logged as
  events, and idempotent for mutating tools.
- **Bot tokens are encrypted at rest** (AES-256-GCM, key derived from `CREDENTIALS_KEY`) and never returned by the API.
- **Webhooks** require the per-channel Telegram secret token; updates are deduplicated by `update_id`.
- **Public endpoints** (web chat) are rate-limited per channel/IP and idempotent via `client_message_id`.
- **Secrets in production**: the core refuses `SEED_DEMO`, `PAYMENT_PROVIDER=test`; the agent refuses `LLM_PROVIDER=mock`
  and `STT_PROVIDER=mock` when `APP_ENV=production`.

---

## Observability

- `GET /healthz` (liveness) and `GET /readyz` (readiness: Postgres + Redis for the core; provider config for the agent) on
  both services, plus `GET /metrics` in Prometheus format.
- **Core metrics**: `fy_http_requests_total`, `fy_http_request_duration_seconds`, `fy_agent_tool_calls_total{tool,outcome}`,
  `fy_agent_runs_total{outcome}`, `fy_queue_jobs_total{type,outcome}`, `fy_payments_total{provider,outcome}`.
- **Agent metrics**: `fy_agent_service_runs_total{provider,outcome}`, `fy_agent_service_tool_calls_total`,
  `fy_agent_service_guard_violations_total{rule}`, `fy_agent_service_stt_total`, `fy_agent_service_run_duration_seconds`.
- Structured JSON logs (`slog` in Go, JSON formatter in Python) with request ids; every agent decision, tool call, guard
  violation, handoff, discount decision, payment and follow-up is stored in `agent_events` and visible in *لاگ عامل*.

---

## API contract

[`api/openapi.yaml`](api/openapi.yaml) is the single source of truth for the Go↔Python boundary and the panel API:

- **Owner API** (`/api/*`): auth, team, catalog (+ CSV import), settings, channels, conversations, discount requests,
  agent runs/logs, reports.
- **Internal tool API** (`/internal/tools/*`): 15 tools, all returning `{"ok":true,"data":…}` or
  `{"ok":false,"error":{"code","message"}}`.
- **Agent service** (`/v1/agent/run`, `/v1/stt/transcribe`): request/response including `decisions`, `guard_violations`,
  `tool_calls` and the guard's rule names.

---

## Build log

Each phase started with a short written plan in [`docs/plans/`](docs/plans/).

**Phase 1 — MVP.** Go skeleton, Postgres schema + migrations, multi-tenancy, auth and roles, catalog + CSV import, agent
settings, per-business Telegram bot and web chat behind channel adapters, the 12-tool internal API (13 today) with token auth, rate
limits and idempotency, Redis Streams queue with retries/DLQ, the Python orchestrator with tool loop, reply guard,
fail-closed handoff and STT, inbox + human handoff with summary, sales kanban, full decision/tool logs, and the React
panel (Persian RTL). Tests: Go unit tests, 78 Python tests, panel typecheck/tests/build.

**Phase 2 — Follow-ups, payments, reports, channels.** Cold-lead follow-up sweep with delay/attempt/24h caps, payment
provider interface with hosted test mode and Zarinpal v4 adapter, idempotent payment completion, reports (conversion,
paid rate, handoff rate, revenue, sales by channel), dashboard, Instagram adapter stub that fails closed.

**Phase 3 — Evals, multilingual, release.** Published evaluation with adversarial hallucinating models and a CI
regression gate, panel fa/en dictionaries with a static key-completeness test, OpenAPI contract, Dockerfiles + nginx +
Compose stack, `.env.example`, GitHub Actions CI (Go, Python + evals, panel, contract, Docker smoke test), this README
and screenshots.

**Phase 4 — Trust the loop.** End-to-end conversation smoke in CI (`scripts/smoke.py`), live-model eval mode with a manual
workflow, guard support for Persian number words and non-numeric delivery promises, Go↔Python contract fixtures checked
from both sides, and the eval set grown from 45 to 49 cases.

**Phase 5 — Orders, money and stock.** Delivery details (`set_delivery_info` tool, `requires_shipping` on catalog items,
`missing_delivery_info` refusal, snapshot on the order), payment deadline (`PAYMENT_TTL_MINUTES`) with an expiry sweep that
cancels unpaid orders, restores stock and tells the customer, late payments that re-take stock atomically or flag the
order for review, cancel/fulfil owner actions with an orders API and a panel «سفارش‌ها» page, orders in the conversation
detail, Zarinpal pending-payment reconciliation, and an end-to-end smoke that drives the whole order flow.

**Phase 6 — Appointments, reminders, notifications.** Appointments API (`GET /api/appointments`, cancel, complete), the panel
«نوبت‌ها» weekly calendar (Jalali day labels, status filters, confirm dialogs, reminder state), the customer-facing
`get_my_appointments` / `cancel_appointment` tools with prompt rules and mock flows, one-shot reminder sweeps
(`reminder_hours_before`, custom template with `{name}`/`{service}`/`{time}`, working-hours gated), and owner
notifications: Telegram linking through the business bot (`/start <code>`), a JSON webhook sink, notifications for
orders, payments, flagged late payments, appointments, handoffs, pending discounts and dead-letter escalations —
duplicated per event and rate-limited.

---

## License

MIT — see [`LICENSE`](LICENSE).
