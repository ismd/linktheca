## Project overview

Linktheca is an open-source, self-hosted read-it-later service with semantic news monitoring. Users save links and articles to read later and, separately, describe topics in natural language; a crawler ingests RSS/Atom feeds and surfaces new articles that match those topics. Topic matching uses two models that run locally (no external API): one finds the articles close to a topic, the other, the judge, reads them and decides.

## Architecture

A monorepo containing a single Go module and binary, with clean boundaries between modules:

- **Library** (`internal/library`, UI section **Library**) — read-it-later: links the user saved by hand, and nothing else.
- **Radar** (`internal/radar`, UI section **Radar**) — news monitoring: topics, feeds (a shared catalog plus personal feeds), crawling, matching (vectors pick the articles worth reading, the judge decides), and learning from user feedback on findings. Contains only articles found by the crawler.
- **Core** (`internal/core`) — shared services: config, auth (JWT, argon2id), content extraction and sanitizing, the client of the model server (`llama`), media fetching, SSRF-safe networking (`netsafe`), DB/migrations, HTTP helpers, logging.
- `internal/server` wires everything together and builds the chi router; `internal/auth` holds the auth HTTP module.

Rules:
- **`library` and `radar` never import each other.** If one needs the other, it declares an interface at the point of use and `server.go` injects the implementation.
- Every module follows `store → service → http`: the store knows only SQL (pgx, no ORM), the service holds business logic, and the HTTP handlers stay thin.
- **Library and Radar don't mix** — a key UX decision. What the user saved and what the crawler found live in separate sections, so the saved list isn't diluted by crawler noise.
- Radar can be switched off with `LINKTHECA_RADAR_ENABLED=false`; Linktheca then works as a plain read-it-later service and needs no models. Optional LLM features (planned, opt-in, via cloud APIs) are meant to have their own flag, independent of Radar.
- Links from personal feeds are untrusted input: all outbound fetches go through `internal/core/netsafe`.

Not implemented yet: notifications (email/push/in-UI), sources other than RSS/Atom, and LLM features.

## Tech stack

- **Backend:** Go, chi, pgx, Postgres with pgvector, River (Postgres-backed job queue), goose migrations (`migrations/`, embedded and applied at startup).
- **Radar's models:** self-hosted [llama.cpp](https://github.com/ggml-org/llama.cpp) in router mode (`compose.models.yaml`) with F2LLM-v2-1.7B for vectors and NVIDIA-Nemotron-3.5-Decision-8B as the judge. `internal/radar/constants.bin`, the read cutoff and the prompts were measured with these exact files: another model needs them measured anew.
- **Frontend:** `web/`, a separate npm project — React + TypeScript, Vite, React Router, TanStack Query, Tailwind, shadcn/ui, Vitest.
- **Mobile:** a Flutter client is planned in a separate repository; this repo only provides the JSON API with Bearer tokens.
- **Deployment:** Docker Compose (`compose.prod.yaml`: Postgres, the models, backend, nginx serving the web build). A backend can also run as a worker without the site (`LINKTHECA_SITE_ENABLED`, `LINKTHECA_RADAR_QUEUES`).

Helper binaries live in `cmd/`: `linktheca-server` (API + workers), `radar-sim` (see why an article is or isn't in a topic), and `radar-backfill-content`.

## Commands

Backend (see `Makefile`):
- `make dev-db` / `make dev-run` — start Postgres and the models in Docker (7.6 GB to download the first time) and run the backend against them
- `make test` — all Go tests (integration tests use testcontainers, so Docker is required)
- `make test-unit` — unit tests only (`-short`)
- `make smoke-radar` — smoke tests with the real models from `make dev-db` (slow)
- `make lint` — `go vet`

Frontend (from `web/`): `npm run dev`, `npm test`, `npm run lint`, `npm run typecheck`, `npm run build`.

CI (`.github/workflows/ci.yml`) runs go vet, the Go tests, and the frontend lint, typecheck, tests, and build.

## Design documents

Specs and implementation plans live in `docs/superpowers/specs/` and `docs/superpowers/plans/`. Read the relevant spec before changing a feature; `2026-04-10-architecture-design.md` is the base architecture. Some details there have since changed; how Radar matches is described in `2026-12-29-radar-judge-design.md`.

## Prototype

`prototype/index.html` is a visual UI prototype: a single HTML page with hash routing on the Tailwind CDN. It's used to discuss design and UX and isn't part of the production code. It set the visual direction (an editorial, literary aesthetic; warm paper with a vermillion accent) and the main screens: Library, Radar, Topic view, Article reader, Settings. The prototype uses Fraunces + Newsreader + JetBrains Mono; the production frontend uses Newsreader + IBM Plex Mono (see `web/src/styles/globals.css`).

## Similar projects

- [Karakeep](https://karakeep.app/)
- [Linkwarden](https://linkwarden.app/)
- [Wallabag](https://wallabag.org/)
- [changedetection.io](https://changedetection.io/) — monitors pages for changes (not semantic)
