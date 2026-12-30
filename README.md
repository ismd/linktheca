# Linktheca

Self-hosted read-it-later with semantic news monitoring.

Linktheca lets you save links and articles for later reading, and — independently — watches the web for new articles that match topics you care about. Both pieces run on your own server. No cloud services are required for core functionality.

## What it does

- **Library** — your read-it-later list. Articles you save, parsed and stored locally.
- **Radar** — semantic news monitoring. You name a topic in your own words, "Docker images for pentest"; a crawler ingests feeds and downloads the article behind each item, and a language model on your own server reads the ones that come close and decides whether they are about it. Not by keywords: "My CTF setup: BlackArch in Docker" is found.

Library and Radar are deliberately kept separate: the things you saved don't get mixed with what the crawler found.

## How it works

- **Backend:** Go, Postgres (with [pgvector](https://github.com/pgvector/pgvector)).
- **Frontend:** React + TypeScript (Vite, TanStack Query, Tailwind).
- **Radar's models**, both in one [llama.cpp](https://github.com/ggml-org/llama.cpp) container, no external API: [F2LLM-v2-1.7B](https://huggingface.co/codefuse-ai/F2LLM-v2-1.7B) (Apache 2.0) picks the articles close to a topic, and [NVIDIA-Nemotron-3.5-Decision-8B](https://huggingface.co/nvidia/NVIDIA-Nemotron-3.5-Decision-8B-BF16) (OpenMDW 1.1), the judge, reads them.
- **LLM features** (optional, off by default) — opt-in, via cloud APIs.

Radar and any LLM features are guarded by independent flags; you can run Linktheca as a plain read-it-later if that's all you want.

## Quick start (dev)

```sh
make dev-db          # start Postgres and Radar's models in Docker (the first time downloads 7.6 GB)
make dev-run         # run the backend
cd web && npm run dev
```

See `Makefile` for the full set of targets (tests, lint, build).

To see why an article is or isn't in a topic, run the `radar-sim` tool. It lists the closest articles for a topic or for a text you type, with their search score, the judge's answer and where they stand. It reads the same `LINKTHECA_DB_DSN` / `LINKTHECA_RADAR_MODELS_URL` variables as the backend:

```sh
go run ./cmd/radar-sim -topics                        # topic ids and how far they are checked
go run ./cmd/radar-sim -topic 3                       # what a topic's articles were answered
go run ./cmd/radar-sim -q "webauthn passkeys" -judge  # ask the judge about a fresh text
go run ./cmd/radar-sim -h                             # all flags
```

## Requirements

Memory is dominated by the two models. They take turns, so only the bigger one counts: the judge needs 5.8 GB while it reads, the search model 2 GB. Postgres, the backend, nginx and the OS together fit in about 1 GB.

- **With Radar: 8 GB and some swap minimum, 16 GB recommended.** From 16 GB on set `LINKTHECA_MODELS_LOADED=2`: both models stay in memory, and Radar saves the 5 to 20 seconds of switching.
- **With Radar, without the judge: 4 GB.** `LINKTHECA_RADAR_JUDGE_ENABLED=false` leaves only the search model. Radar then makes about five times the errors.
- **Without Radar: 1 GB minimum, 2 GB recommended.** With `LINKTHECA_RADAR_ENABLED=false` no model is downloaded or loaded.

Disk: 7.6 GB for the models, plus Postgres data and saved images (10 MB each at most).

Radar works in the background, and the site never waits for it. On four modern cores the search model takes 2 to 3 seconds per new article and the judge about 10 per article it reads, about 3 of 100 for each topic: 1,000 articles a day and ten topics keep it busy for some two hours. A graphics card needs a fraction of that, even one built into the processor. For Intel and AMD set `LINKTHECA_MODELS_IMAGE=ghcr.io/ggml-org/llama.cpp:server-vulkan-b13709` and add `devices: ["/dev/dri:/dev/dri"]` to the `models` service; for NVIDIA it is `server-cuda-b13709` and `gpus: all`.

## Production

`compose.prod.yaml` brings up Postgres, Radar's models, the Go backend, and the web frontend behind nginx. It includes `compose.models.yaml`, so copy both files to the server. Set `POSTGRES_PASSWORD` and `JWT_SECRET` in the environment.

```sh
docker compose -f compose.prod.yaml up -d
```

The first start downloads the models; the site works meanwhile. See `.env.example` for every setting.

### More than one server

**The models on a server of their own**, for example one with a graphics card: put `compose.models.yaml` there and next to it a `compose.yaml` that publishes the port:

```yaml
services:
  models:
    extends:
      file: compose.models.yaml
      service: models
    ports:
      - "10.0.0.2:8080:8080" # this server's private address
volumes:
  linktheca_models:
```

The model server asks for no password, so keep the port on a private network. On the main server set `LINKTHECA_RADAR_MODELS_URL=http://10.0.0.2:8080`; its own `models` container then stays idle.

**Background work on several servers**: run the backend on each of them with the same settings and the same database. `LINKTHECA_SITE_ENABLED=false` turns the site off, and `LINKTHECA_RADAR_QUEUES` says what a server works on: `radar_models` next to a graphics card, `none` on a server that only serves the site. Leave `radar_fetch` to one of them, because the pauses between requests to the same website are kept per server.

## Status

Active development. APIs and schema may still change.

## License

[AGPL-3.0](LICENSE). If you run a modified version of Linktheca as a network service, you must offer its source code to your users.
