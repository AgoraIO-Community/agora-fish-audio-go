# Agora Agent Service

Gin-based Agora Conversational AI backend using the official Go SDK: `github.com/AgoraIO/agora-agents-go/v3`.

## Quick Start

Recommended from the repo root.

Repo setup:

```bash
make setup
```

Setup preserves a configured `server/.env` and copies a legacy `server/.env.local` when needed. The completion message reflects the credential state. Setup and `doctor-local` replace an untouched example file with configured legacy credentials.

Agora credentials (copy the example first so the Fish lines are kept):

```bash
cp server/.env.example server/.env
agora project env write server/.env   # or: agora quickstart env write .
```

Run the app:

```bash
make dev
```

This assumes the Agora CLI is installed and logged in. The command uses the project selected in your Agora CLI context, which is usually your default account project.

`make setup` installs or refreshes both the Go backend dependencies and the frontend workspace dependencies. `make dev` runs the Gin backend and the Next.js frontend together, with the frontend proxying `/api/*` requests to the backend.

If you are not using the Agora CLI, edit `server/.env` and fill in all four values by hand.

Backend-only workflow from `server/`:

```bash
cp .env.example .env
go mod tidy
gofmt -w *.go cmd/fake-server/*.go
go test ./...
go build -o ./bin/agora-fish-audio-go .
go run .
```

Backend-only Agora CLI env write from `server/`:

```bash
agora quickstart env write ..
```

Required env vars:

- `AGORA_APP_ID`
- `AGORA_APP_CERTIFICATE`

Optional:

- `PORT`

Example:

```bash
AGORA_APP_ID=your_agora_app_id
AGORA_APP_CERTIFICATE=your_agora_app_certificate
PORT=8000
```

`.env.example` is only the reference template. The recommended setup flow is to let the Agora CLI write the real values into `.env`.

If you still need to authenticate with the CLI:

```bash
agora login
```

To select a specific existing project before writing env values, run this from the repo root:

```bash
agora project use <project-id-or-name>
agora quickstart env write .
```

To create a new project instead of using your default project:

```bash
agora project create my-first-voice-agent --feature rtc --feature convoai
agora project use my-first-voice-agent
agora quickstart env write .
```

## API Endpoints

- `GET /get_config`
- `POST /startAgent`
- `POST /stopAgent`

`/get_config` returns a one-hour client token (`agentkit.GenerateClientToken`, RTC + RTM only; it cannot call the REST API). Channels over 64 bytes and UIDs over 2147483647 return `400`. `/startAgent` starts an ephemeral session (`POST /v1/projects/{appid}/sessions/ephemeral`) with a single-MLLM realtime pipeline on Fish Audio Realtime-1 Mini (`vendors.NewFishAudioRealtime`, which sends `vendor: openai` underneath and defaults to URL `wss://api.fish.audio/v1/realtime`, model `realtime-1-mini`, with caller transcripts on by default (the SDK sends an empty `input_audio_transcription` object, which Fish requires for them; Fish uses its own transcription model and sends one transcript per completed turn); voice from `FISH_AUDIO_VOICE_ID`). The prompt and greeting are set on the agent. Fish Audio Realtime is an Early Access provider, so the SDK adds `agora-feature: fish-audio` to the start request. The returned `agent_id` is the v3 session ID. `/stopAgent` uses the live session handle when known, otherwise `client.Sessions.Stop` by session ID (`POST /v1/projects/{appid}/sessions/{id}:stop`); `404` and `409` `TaskNotRunning` / `TaskConflict` count as already stopped.

Required env: `AGORA_APP_ID`, `AGORA_APP_CERTIFICATE`, `FISH_AUDIO_API_KEY`, `FISH_AUDIO_VOICE_ID` (see `.env.example`). The SDK is `github.com/AgoraIO/agora-agents-go/v3` v3.0.0, which uses the global host `https://agents.api.agora.io`.

### Turn detection (VAD)

Fish's own turn detection is the default: unset or empty `FISH_TURN_DETECTION` (and `server_vad`) sends `pipeline.turn_detection: {"type":"server_vad"}`, so Fish decides turns itself. Set `FISH_TURN_DETECTION=agora` in `server/.env` to send `{"type":"agora_vad"}` (Agora VAD) instead. Any other value fails at startup. Fish's realtime API ignores `threshold`, `silence_duration_ms` and `prefix_padding_ms` (it applies only `eagerness`, `create_response`, `interrupt_response`), so no other turn detection settings are sent. The server logs one line per agent start, for example `turn_detection: server_vad {}`. Restart the server after changing the value.

Manual checks:

```bash
curl 'http://127.0.0.1:8000/get_config?uid=1234&channel=manual-check'
curl -X POST 'http://127.0.0.1:8000/startAgent' \
  -H 'Content-Type: application/json' \
  -d '{"channelName":"manual-check","rtcUid":9999,"userUid":1234}'
curl -X POST 'http://127.0.0.1:8000/stopAgent' \
  -H 'Content-Type: application/json' \
  -d '{"agentId":"fake-agent-9999"}'
```

## Verification

```bash
gofmt -w *.go cmd/fake-server/*.go
go test ./...
go build -o ./bin/agora-fish-audio-go .
make verify-backend
```

From the repo root, the real local smoke check is:

```bash
make doctor-local
make verify-local-go
```

## Repo Fit

- Local full-stack mode: Next rewrites proxy here through `AGENT_BACKEND_URL`
- Deployment mode: deploy this service separately and point the Next app's `AGENT_BACKEND_URL` at it
- This backend uses Gin plus the official Go Agent Server SDK, not a hand-written direct REST client
