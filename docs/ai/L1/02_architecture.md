# 02 Architecture

> Split frontend + backend in one repo: Next.js browser app proxies `/api/*` to a Go Gin service that drives the Agora Conversational AI managed agent.

## High-Level Topology

```
   Browser tab                       Next.js (client/)              Go (server/)
   ┌────────────────────┐    fetch  ┌──────────────────────┐ HTTP  ┌─────────────────────┐
   │ LandingPage.tsx    │──────────▶│ /api/get_config      │──────▶│ GET  /get_config    │
   │ ConversationCmp.tsx│           │ /api/startAgent      │──────▶│ POST /startAgent    │
   │ AgoraVoiceAI       │◀──────────│ /api/stopAgent       │──────▶│ POST /stopAgent     │
   │ agora-rtc-react    │  JSON     │ next.config.ts       │       │ Gin + CORS          │
   │ agora-rtm          │           │  rewrites()          │       │ Agent Server SDK    │
   └─────┬──────┬───────┘           └──────────────────────┘       └──────────┬──────────┘
         │      │ RTM data                                                    │ HTTPS
         │ RTC  │                                                             ▼
         ▼      ▼                                                  Agora Conversational AI
   Agora media + RTM cloud                                          (Fish Realtime MLLM)
```

## Voice Session Lifecycle

1. `LandingPage` calls `getConfig()` → `GET /api/get_config` → Gin returns `data: { app_id, token, uid, channel_name, agent_uid }`. The token is a client token (RTC + RTM only).
2. In parallel:
   - `startAgent(channel_name, Number(agent_uid), Number(uid))` → `POST /api/startAgent` → Gin starts an ephemeral agent session; `agent_id` in the response is the v3 session ID.
   - `new AgoraRTM.RTM(appId, uid).login({ token })` → `subscribe(channel_name)`.
3. `ConversationComponent` mounts inside a dynamic `AgoraRTCProvider` (client held in `useRef` for StrictMode safety) and:
   - `useJoin` joins the RTC channel.
   - `AgoraVoiceAI.init({ rtcEngine, rtmEngine: rtmClient })` wires transcripts, state, metrics.
   - `subscribeMessage(channel_name)` opens the toolkit's RTM channel for events.
4. End: `stopAgent(agentId)` → `POST /api/stopAgent` → Gin stops the session. `rtmClient.logout()` follows.
5. Renewal: on RTC `token-privilege-will-expire`, the client fetches `getConfig()` twice (once for RTC `client.uid`, once for the stored `agoraData.uid`) and renews RTC + RTM separately.

## How `/api/*` Reaches Gin

`client/next.config.ts`:

```ts
async rewrites() {
  const backendUrl = (process.env.AGENT_BACKEND_URL ?? '').trim();
  if (!backendUrl) return [];
  return [
    { source: '/api/get_config',   destination: `${backendUrl}/get_config` },
    { source: '/api/startAgent',   destination: `${backendUrl}/startAgent` },
    { source: '/api/stopAgent',    destination: `${backendUrl}/stopAgent` },
  ];
}
```

If `AGENT_BACKEND_URL` is unset/empty, **no rewrites register** — the client cannot reach the backend. `make dev` exports `AGENT_BACKEND_URL=http://localhost:8000` before starting Next.

`client/scripts/verify-api-contracts.ts` also asserts that **no `client/app/api/**/route.ts` files exist** — this client is rewrite-only.

## Go Backend Shape

`server/main.go`:

- `gin.Default()` with `cors.AllowAll`-style middleware.
- Routes: `GET /get_config`, `POST /startAgent`, `POST /stopAgent`.
- `loadEnvFiles` reads `.env` from the current working directory.
- Handlers wrap responses as `gin.H{ "code": 0, "data": ..., "msg": "success" }`.

`server/agent.go`:

- `agentService` holds the `agentkit.AgoraClient` built from app ID / app certificate credentials. No `Area` is set, so the SDK uses the global host `https://agents.api.agora.io`.
- `generateConfig(channel, uid)` treats missing, zero, and negative UIDs as "generate a usable UID", rejects channels over 64 bytes and UIDs over 2147483647, then calls `agentkit.GenerateClientToken` (RTC + RTM only) with `ExpiresInHours(1)`.
- `agent()` constructs `agentkit.NewAgent(...)` with `WithInstructions(adaPrompt)`, `WithGreeting(...)`, `WithRealtimeTurnDetection(...)` and `WithMllm(vendors.NewFishAudioRealtime(...))`. `start(...)` validates the request, then calls `s.agent().CreateSession(...)` + `session.Start(ctx)`, which posts an ephemeral session (`POST /v1/projects/{appid}/sessions/ephemeral`) with `agora-feature: fish-audio`.
- `stop(agentId)` ends the session via the in-memory handle; the fallback `v3SessionStopper` calls `client.Sessions.Stop` by session ID (`POST /v1/projects/{appid}/sessions/{id}:stop`). `sessionAlreadyStopped` treats `404` and `409` `TaskNotRunning` / `TaskConflict` as success.

## Agent Defaults (server/agent.go)

| Stage | Vendor           | Config highlights |
| ----- | ---------------- | ----------------- |
| MLLM  | `FishAudioRealtime` (sends `vendor: openai`) | SDK defaults: `URL: wss://api.fish.audio/v1/realtime`, `Model: realtime-1-mini`, caller transcripts on by default (SDK sends empty `input_audio_transcription: {}`; Fish uses its own model; one transcript per completed turn); set by the demo: `APIKey: $FISH_AUDIO_API_KEY` (sent as `credential: {mode: byok}`), `Voice: $FISH_AUDIO_VOICE_ID` |

The Ada prompt and the greeting are set on the agent (`agentkit.WithInstructions`, `agentkit.WithGreeting`), not on the MLLM vendor. The pipeline is `pipeline.mode: realtime` with a single `mllm` block: no STT, LLM, or TTS config is set, and `pipeline.turn_detection` defaults to `{"type":"server_vad"}` (`FISH_TURN_DETECTION=agora` switches to `agora_vad`) via `agentkit.WithRealtimeTurnDetection`. Fish Audio Realtime is an Early Access provider: the SDK runs it as an ephemeral session and adds `agora-feature: fish-audio` to the start request.

Session options: `IdleTimeout: 30` (`lifecycle.idle_timeout_ms: 30000`), `MaxDuration: 3600` seconds (`lifecycle.max_duration_ms: 3600000`), `AudioScenario: "chorus"` (`transport.audio_scenario`). Transport: `{type: rtc, channel, uid (agent UID), subscribe_uids [user UID], token}`.

## Why This Shape

- Backend in Go gives a tested production-style host for Agora's Conversational AI calls.
- Next.js rewrites hide backend placement from the browser — `/api/*` is the only URL the client knows.
- Single repo keeps client and backend changes reviewable together while preserving deploy separation.

## Related Deep Dives

- [Managed Agent Config](L2/managed_agent_config.md) — Full `agent.go` chain and tunable fields.
- [Session Lifecycle](L2/session_lifecycle.md) — Detailed client orchestration including renewal.
- [Verification Scripts](L2/verification_scripts.md) — How the contract harness asserts the proxy boundary.
