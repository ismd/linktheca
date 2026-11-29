## Project overview

Linktheca is an open-source, self-hosted read-it-later service with semantic news monitoring. Users save links and articles to read later and, separately, describe topics in natural language; a crawler ingests RSS/Atom feeds and surfaces new articles that match those topics. Topic matching uses embeddings computed locally (no external embedding API).

## Architecture

A monorepo containing a single Go module and binary, with clean boundaries between modules:

- **Library** (`internal/library`, UI section **Library**) — read-it-later: links the user saved by hand, and nothing else.
- **Radar** (`internal/radar`, UI section **Radar**) — news monitoring: topics, feeds (a shared catalog plus personal feeds), crawling, embedding, matching, and learning from user feedback on findings. Contains only articles found by the crawler.
- **Core** (`internal/core`) — shared services: config, auth (JWT, argon2id), content extraction and sanitizing, embeddings client (TEI), media fetching, SSRF-safe networking (`netsafe`), DB/migrations, HTTP helpers, logging.
- `internal/server` wires everything together and builds the chi router; `internal/auth` holds the auth HTTP module.

Rules:
- **`library` and `radar` never import each other.** If one needs the other, it declares an interface at the point of use and `server.go` injects the implementation.
- Every module follows `store → service → http`: the store knows only SQL (pgx, no ORM), the service holds business logic, and the HTTP handlers stay thin.
- **Library and Radar don't mix** — a key UX decision. What the user saved and what the crawler found live in separate sections, so the saved list isn't diluted by crawler noise.
- Radar can be switched off with `LINKTHECA_RADAR_ENABLED=false`; Linktheca then works as a plain read-it-later service and doesn't need TEI. Optional LLM features (planned, opt-in, via cloud APIs) are meant to have their own flag, independent of Radar.
- Links from personal feeds are untrusted input: all outbound fetches go through `internal/core/netsafe`.

Not implemented yet: notifications (email/push/in-UI), sources other than RSS/Atom, and LLM features.

## Tech stack

- **Backend:** Go, chi, pgx, Postgres with pgvector, River (Postgres-backed job queue), goose migrations (`migrations/`, embedded and applied at startup).
- **Embeddings:** self-hosted [text-embeddings-inference](https://github.com/huggingface/text-embeddings-inference) running `BAAI/bge-m3`.
- **Frontend:** `web/`, a separate npm project — React + TypeScript, Vite, React Router, TanStack Query, Tailwind, shadcn/ui, Vitest.
- **Mobile:** a Flutter client is planned in a separate repository; this repo only provides the JSON API with Bearer tokens.
- **Deployment:** Docker Compose (`compose.prod.yaml`: Postgres, TEI, backend, nginx serving the web build).

Helper binaries live in `cmd/`: `linktheca-server` (API + workers), `radar-sim` (inspect match scores), `reembed-topics`, and `radar-backfill-content`.

## Commands

Backend (see `Makefile`):
- `make dev-db` / `make dev-run` — start Postgres in Docker and run the backend against it
- `make test` — all Go tests (integration tests use testcontainers, so Docker is required)
- `make test-unit` — unit tests only (`-short`)
- `make smoke-radar` — smoke tests against a real TEI (slow)
- `make lint` — `go vet`

Frontend (from `web/`): `npm run dev`, `npm test`, `npm run lint`, `npm run typecheck`, `npm run build`.

CI (`.github/workflows/ci.yml`) runs go vet, the Go tests, and the frontend lint, typecheck, tests, and build.

## Design documents

Specs and implementation plans live in `docs/superpowers/specs/` and `docs/superpowers/plans/`. Read the relevant spec before changing a feature; `2026-04-10-architecture-design.md` is the base architecture. Some details there have since changed (e.g. Ollama was replaced by TEI).

## Prototype

`prototype/index.html` is a visual UI prototype: a single HTML page with hash routing on the Tailwind CDN. It's used to discuss design and UX and isn't part of the production code. It set the visual direction (an editorial, literary aesthetic; warm paper with a vermillion accent) and the main screens: Library, Radar, Topic view, Article reader, Settings. The prototype uses Fraunces + Newsreader + JetBrains Mono; the production frontend uses Newsreader + IBM Plex Mono (see `web/src/styles/globals.css`).

## Similar projects

- [Karakeep](https://karakeep.app/)
- [Linkwarden](https://linkwarden.app/)
- [Wallabag](https://wallabag.org/)
- [changedetection.io](https://changedetection.io/) — monitors pages for changes (not semantic)
