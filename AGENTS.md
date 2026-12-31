# AGENTS.md

ForoushYar: multi-tenant Persian sales/booking agent. Long architecture/feature docs live in `README.md`; this file only lists what is easy to get wrong.

## Layout and real entrypoints

- `core/` — Go 1.21 core (owner API, tool API, worker, Redis queue, payments, channels). Entrypoint `core/cmd/server/main.go`. Migrations are embedded SQL in `core/internal/db/migrations/`, applied in lexical order; append a new numbered file, never edit one already applied.
- `agent/` — Python 3.12 FastAPI service. No DB access: reaches core only via `/internal/tools/*` with per-run scoped tool tokens. Key files: `app/orchestrator.py` (loop, prompt rules, fail-closed), `app/guard.py` (post-reply deterministic guard), `app/message_gate.py` (pre-LLM abuse/off-topic/noise gate), `app/providers.py` (LLM + deterministic `MockProvider` policy), `app/tool_specs.py` (`TOOL_SPECS_FULL` and `TOOL_SPECS_COMPACT`), `app/tool_router.py` (compact-mode only), `app/tool_client.py`.
- `panel/` — React 18 + TS + Vite. `npm run preview:mock` serves the built panel against the fixture API in `panel/scripts/preview-server.mjs`; its DTOs must mirror the Go core. `vite.config.ts` proxies `/api`, `/webhooks`, `/pay`, `/widget.js` to `VITE_API_PROXY` (default `http://localhost:8080`).
- `api/openapi.yaml` — contract for owner API, tool API and agent service. `api/fixtures/run_request.json` / `run_response.json` pin the Go↔Python run contract and are checked from both sides (`core/internal/agentclient`, `agent/tests/test_contract.py`).
- `scripts/` — stdlib-only checks against a running stack: `smoke.py` (`SMOKE_PASSWORD` or `DEMO_OWNER_PASSWORD`), `live_check.py` (`LIVE_PASSWORD`), `live_agent_check.py` (needs LLM env, no DB).

## Commands (mirror `.github/workflows/ci.yml`)

- **Go core** (from `core/`): `gofmt -l .` must be empty; `go build ./...`; `go vet ./... && go vet -tags=integration ./...`; `go test -race -count=1 ./...`.
  - Integration tests need PostgreSQL 16 + pgvector and `TEST_DATABASE_URL=... go test -tags=integration -count=1 -run TestIntegration ./internal/api/`. They skip without `TEST_DATABASE_URL`; Redis is replaced by miniredis. Single test: `go test ./internal/api/ -run TestName`.
- **Python agent** (from `agent/`): `python -m pip install -r requirements.txt -r requirements-dev.txt`; `python -m pytest`. `tests/conftest.py` sets the test env (`INTERNAL_API_TOKEN`, `LLM_PROVIDER=mock`, `STT_PROVIDER=mock`, `APP_ENV=test`); a bare `python` import of `app.*` without env fails settings validation.
  - Mock evals: `python -m evals.run_evals` (69 cases). It **rewrites tracked files** `agent/evals/report.json` and `REPORT.md`, so expect a git diff after running; mock mode requires every case to pass. `tests/test_evals.py` also runs the mock eval regression gate inside pytest.
  - Live evals: `python -m evals.run_evals --provider openai` writes gitignored `report-live.json` / `REPORT-live.md`. Mock-only wording/exact-arg checks are ignored; live behavior uses semantic `live_expect` checks in `dataset.json`. Only golden-rule metrics and provider errors gate the exit code. `--only id1,id2` / `--only category` and `--limit N` run subsets, but a subset without adversarial cases exits nonzero because safety metrics have denominator 0 — ignore that exit code for subsets.
- **Panel** (from `panel/`): `npm ci`, `npm run typecheck`, `npm test` (vitest, node env), `npm run build`. The i18n test statically scans every `t("...")` call and checks both fa/en dictionaries — add new keys to both.
- **OpenAPI validation** runs only in CI: parses `api/openapi.yaml`, checks no dangling `$ref` and every operation has `responses`.
- **Docker smoke** in CI builds compose with `LLM_PROVIDER=mock`, waits for `/readyz`, then runs `scripts/smoke.py`.

## Config and env

- Core config reads process env plus `.env`, then `../.env` (repo root). Agent reads process env only — it does not load `.env`. `.env.example` documents every variable.
- `docker-compose.yml` has no inline secrets: required vars come from `.env` (`${VAR:?}`). With `APP_ENV` anything other than `development`, core rejects sample/placeholder secrets and short secrets, refuses `SEED_DEMO` and `PAYMENT_PROVIDER=test`; agent refuses `LLM_PROVIDER=mock` / `STT_PROVIDER=mock`. `DEMO_OWNER_PASSWORD` is required whenever the demo is seeded.
- `LLM_COMPACT_REQUESTS` is an opt-in escape hatch (default `false`); compact requests must stay under 8 KB and have their own eval/pytest coverage. Production path is full prompt + all tools + full history.

## Invariants — do not weaken to make tests pass

- **Golden rule**: the agent never states a price, stock level, discount, delivery time, payment link or open slot that is not backed by a successful tool result. Above-cap discounts stay hidden until owner approval. Enforced by tool-only data, `guard.py`, fail-closed handoff, and the message gate — not just prompt wording. Evals measure this; don't loosen guard/gate/prompt rules to silence a failure.
- **Tenant isolation**: business id comes only from the signed token (`typ:"access"` for owner API, `typ:"tool"` for tool API); never from request body/query. Every query/update/delete is filtered by `business_id`; foreign ids return 404. Integration tests attack this directly.
- **LLM errors are never retried**: one attempt, then an honest handoff (`llm_error`), HTTP 200 with `handoff=true`. Fail-closed on any tool failure.
- **Adding or changing a tool** touches: core handler/route in `core/internal/api/` (`tools_core.go`, `tools_commerce.go`, `orders.go`, `appointments.go`), `agent/app/tool_specs.py` (both FULL and COMPACT entries), `agent/app/tool_client.py`, prompt rules / mock policy in `agent/app/orchestrator.py` + `providers.py` (and `tool_router.py` if compact routing needs it), `agent/tests/fakes.py` (`FakeCore` mirrors the real tool contract), and `api/openapi.yaml`.
- **Message gate false positives** are a recurring bug class: delivery messages (phone/address, surnames like «امام پور»), «هر کس», «کونگ فو», «جنگ با چین و چروک» must not be classified as abuse/off-topic. Keep the test cases in `agent/tests/test_message_gate.py` green.
- README test counts, metrics and case counts drift over time; trust CI config and current code over README prose.
