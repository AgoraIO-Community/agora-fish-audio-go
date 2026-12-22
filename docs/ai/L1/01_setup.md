# 01 Setup

> Local environment for the two-process Go + Next.js recipe: prerequisites, env vars, and verification commands wired through the `Makefile`, root `package.json`, and `client/scripts/`.

## Prerequisites

- **Go** 1.23.* / 1.24.* / 1.25.* / 1.26.* / 2.* (matched by `make doctor-local`).
- **Node**: any version the pinned **`pnpm@10.23.0`** supports (root `package.json` `packageManager`).
- **pnpm** 10.23.0 (enforced by the workspaces config; the root `package.json` is a pnpm workspace).
- Agora project with App ID + App Certificate and Conversational AI enabled.
- A Fish Audio API key and a Fish voice ID. Fish Audio Realtime is an Early Access provider (the SDK adds the `agora-feature: fish-audio` header).

## Install

```bash
make setup
# or:
pnpm install
cd server && go mod tidy
```

`make setup` chains `setup-env`, `setup-backend`, and `setup-frontend`. Setup preserves a configured `server/.env`, copies a legacy `server/.env.local` to `server/.env` when needed, or seeds `server/.env` from `server/.env.example`. If the seeded file has both example values and a CLI version writes valid credentials to the legacy path, `setup-env` and `doctor-local` copy those credentials into `server/.env`. The completion message omits the credential-writing command when the resulting file has non-placeholder Agora credentials. Backend setup runs `go mod tidy`; frontend setup runs `pnpm install` when `node_modules/` is missing.

### Manual setup (without `agora init`)

1. `git clone https://github.com/AgoraIO-Community/agora-fish-audio-go` and `cd agora-fish-audio-go`
2. `cp server/.env.example server/.env`
3. `agora project env write server/.env` (run `agora project use <project>` first, or pass `--project <name-or-id>`), or `agora quickstart env write .`
4. Fill in `FISH_AUDIO_API_KEY` and `FISH_AUDIO_VOICE_ID` in `server/.env`.

Run `cp` first: `agora project env write` on a clone without an env file writes only the two Agora keys and no Fish lines.

## Environment Variables

`server/.env.example`:

```
AGORA_APP_ID=your_agora_app_id
AGORA_APP_CERTIFICATE=your_agora_app_certificate
FISH_AUDIO_API_KEY=your_fish_audio_api_key
FISH_AUDIO_VOICE_ID=your_fish_audio_voice_id
PORT=8000
```

| Variable                 | Process     | Required | Notes                                                                 |
| ------------------------ | ----------- | -------- | --------------------------------------------------------------------- |
| `AGORA_APP_ID`           | Go (server) | Yes      | Loaded in `newAgentService`.                                          |
| `AGORA_APP_CERTIFICATE`  | Go (server) | Yes      | Loaded in `newAgentService`; never exposed to the browser.            |
| `FISH_AUDIO_API_KEY`     | Go (server) | Yes      | Fish MLLM `credential.fields.api_key` (`mode: byok`); add by hand (the Agora CLI does not write it). |
| `FISH_AUDIO_VOICE_ID`    | Go (server) | Yes      | Fish MLLM `params.voice`.                                             |
| `FISH_TURN_DETECTION`    | Go (server) | No       | `server_vad` (default, Fish's own turn-taking) or `agora` (Agora VAD). |
| `PORT`                   | Go (server) | No       | Default `8000` (`main.go`).                                            |
| `AGENT_BACKEND_URL`      | Next build  | Yes for rewrites | Empty/missing means no `/api/*` rewrites are registered.       |
| `NEXT_PUBLIC_AGENT_UID`  | Browser     | No       | Optional override read in `ConversationComponent.tsx`.                |

## Quick Commands

```bash
make setup            # one-time bootstrap
make doctor           # pnpm + node_modules presence
make doctor-local     # adds Go + server/.env + Agora credential presence
make dev              # spawns Gin + Next dev with AGENT_BACKEND_URL set
make fmt              # gofmt server *.go and cmd/fake-server/*.go
make build            # build-backend + build-web
make test             # alias for test-backend → verify-backend → go test ./...
make verify           # alias for verify-web (doctor + verify-web-api + verify-web-build)
make verify-local     # doctor-local + backend + local-go + web-proxy + web-build
make clean            # remove backend bin, node_modules, .next, client/dist
```

Useful narrower targets:

```bash
make verify-web-api      # client/scripts/verify-api-contracts.ts
make verify-web-proxy    # client/scripts/verify-local-proxy.ts
make verify-local-go     # builds cmd/fake-server, runs verify-local-go.ts
make verify-backend      # cd server && go test ./...
make build-backend       # produces server/bin/agora-fish-audio-go
```

The root `package.json` exposes the same workflows under `pnpm run setup`, `pnpm run dev`, `pnpm run verify`, etc. — the Makefile remains the canonical entry point.

## Verification Safety

| Command                | Live Agora? | Notes                                                |
| ---------------------- | ----------- | ---------------------------------------------------- |
| `make doctor`          | No          | pnpm + node_modules sanity                           |
| `make doctor-local`    | No          | Adds Go + env presence                               |
| `make verify-web-api`  | No          | Contract harness with mocked SDK                     |
| `make verify-web-proxy`| No          | Static fake-server smoke                             |
| `make verify-local-go` | No          | Boots `cmd/fake-server`, exercises web → proxy → Go  |
| `make verify-backend`  | No          | `go test ./...` (real SDK against a local Platform API stub) |
| `make verify-web-build`| No          | `pnpm build`                                         |
| `make dev`             | Yes (for use) | Often blocked in sandboxes due to port binding     |

## Common Setup Failures

- `make doctor-local` reports **"Go version not supported"** → install Go 1.23+.
- Doctor fails on missing or placeholder credentials in `server/.env` → run `agora quickstart env write .` for Agora values and add the two Fish values by hand.
- `make verify-web-api` fails on a new route → extend `client/scripts/verify-api-contracts.ts` to cover it.
- `make dev` exits with port-in-use → either Gin or Next is already running; check ports 8000 and 3000.

## Related Deep Dives

- [Verification Scripts](L2/verification_scripts.md) — How the four contract checks differ and when to run each.
