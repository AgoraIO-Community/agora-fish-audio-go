# Agora Conversational AI Demo — Architecture

The UI stays the same across environments. Next owns the browser-facing `/api/*` paths as rewrites; the Go service owns the backend handlers.

## Local Go-Backed Development

```text
Browser
  ↓
Next.js app on :3000
  ↓
/api/* rewrites through AGENT_BACKEND_URL
  ↓
Gin service on :8000
  ↓
Agora Cloud Services
```

- `client` owns the browser UI and the web-facing routes
- `server` owns token generation and agent lifecycle for local development
- `make dev` starts both services together

## Deployed Rewrite Mode

```text
Browser
  ↓
Next.js app
  ↓
/api/* rewrites through AGENT_BACKEND_URL
  ↓
Reachable Gin service
  ↓
Agora Cloud Services
```

- `client` handles the UI and the rewrite facade
- `server` remains required unless the architecture intentionally adds Next route handlers
- `AGENT_BACKEND_URL` must point to the deployed Go service

## Shared Flow

1. `GET /api/get_config` returns app ID, a client token (RTC + RTM only), channel, user UID, and agent UID. Channels over 64 bytes and UIDs over 2147483647 return `400`.
2. `POST /api/startAgent` starts an ephemeral Fish Audio Realtime-1 Mini session (`POST /v1/projects/{appid}/sessions/ephemeral`; `pipeline.mode: realtime` with a single `mllm` block, no STT/LLM/TTS stages) scoped to the requesting user. The prompt and greeting are set on the agent. The SDK detects the Fish config (`vendor=openai`, `model=realtime-1-mini`, `url=wss://api.fish.audio/v1/realtime`), sends the Fish key as a `byok` credential and, because Fish Audio Realtime is an Early Access provider, adds `agora-feature: fish-audio` to the start request. The response's `agent_id` is the v3 session ID.
3. The agent joins RTC, publishes audio, and emits transcript events over RTM.
4. `POST /api/stopAgent` stops the in-memory session handle or falls back to a stateless stop by session ID with `client.Sessions.Stop` (`POST /v1/projects/{appid}/sessions/{id}:stop`, no feature header). `404` and `409` `TaskNotRunning` / `TaskConflict` count as already stopped.

## API Contract

| Endpoint | Method | Description |
|----------|--------|-------------|
| `/get_config` | GET | Generate RTC + RTM config |
| `/startAgent` | POST | Start an agent session |
| `/stopAgent` | POST | Stop an agent session |

The frontend always calls `/api/*`. `client/next.config.ts` rewrites those paths to `AGENT_BACKEND_URL`; no `client/app/api/**/route.ts` handlers exist in this repo.

## Authentication

The Go backend uses app credentials mode with the official Agora Agent Server SDK for Go. Client tokens (RTC + RTM only, from `agentkit.GenerateClientToken`) are generated from `AGORA_APP_ID` and `AGORA_APP_CERTIFICATE`, and REST auth is handled by the SDK. Fish credentials (`FISH_AUDIO_API_KEY`, `FISH_AUDIO_VOICE_ID`) are read by the Go backend only and sent in the `mllm` block (the key as `credential: {mode: byok, fields: {api_key}}`). The SDK (`agora-agents-go/v3` v3.0.0) uses the global host `https://agents.api.agora.io` and adds the `fish-audio` feature header for Fish Audio Realtime automatically.

## References

- [docs/ai/L1/02_architecture.md](./docs/ai/L1/02_architecture.md) — detailed client ↔ server flow
- [docs/ai/L1/03_code_map.md](./docs/ai/L1/03_code_map.md) — where code lives under `client/` and `server/`
- [README.md](./README.md)
