# Phase 3 plan — evidence and release

## Scope
1. **Agent evaluation**: a Persian/Finglish test set with categories for price hallucination, unauthorized discounts, booking accuracy, Finglish and voice. A harness runs the real orchestrator + guardrails against deterministic fixtures and reports per-category error rates. It runs in CI and can also target a live stack.
2. **Multilingual UI**: Persian-first panel and agent strings, English toggle; RTL/LTR switching.
3. **Packaging**: Dockerfiles, Docker Compose (Postgres/pgvector, Redis, core, agent, panel), demo seed, `.env.example`.
4. **CI**: GitHub Actions for Go (with Postgres/Redis services), Python tests + evals, and panel build/tests.
5. **Documentation**: OpenAPI contract, README with problem, architecture diagram, one-command start, screenshots, eval table and security model.

## Acceptance
- `docker compose up --build` starts the full stack, runs migrations and serves the panel.
- CI workflow covers all three services and evals.
- README evaluation table matches the committed eval report.
