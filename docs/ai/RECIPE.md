---
recipe_version: 0.1.0
recipe_status: experimental
recipe_slug: agora-fish-audio-go
recipe_name: Agora Fish Audio Realtime (Go)
extension_points:
  - id: agent.fish
    name: Fish Audio Realtime-1 Mini session (voice, prompt, greeting, turn detection)
  - id: api.routes
    name: Go backend routes exposed through Next rewrites
  - id: ui.conversation
    name: pre-call, conversation, transcript, metrics, and microphone UI
  - id: verification.contracts
    name: API, proxy, local Go, and backend verification harnesses
invariants:
  - id: api.browser-paths
    summary: browser code calls /api/* and never the Go backend URL directly
  - id: routing.rewrite-only
    summary: Next rewrites proxy /api/* to Go; no client/app/api route handlers exist
  - id: secrets.server-only
    summary: AGORA_APP_CERTIFICATE and FISH_AUDIO_API_KEY stay on the Go server
  - id: uid.concrete-rtm
    summary: RTM login and renewal use concrete non-zero UIDs
  - id: agent.fish-early-access
    summary: each start is an ephemeral v3 session; the Fish URL and model stay on the SDK defaults so the SDK adds the agora-feature fish-audio header, and stop-by-ID uses client.Sessions.Stop with no feature header
  - id: audio.mute-sends-silence
    summary: muting sends silence before releasing the mic so server-side turn detection can end the user's turn
stable_contracts:
  - id: env.required
    summary: AGORA_APP_ID, AGORA_APP_CERTIFICATE, FISH_AUDIO_API_KEY and FISH_AUDIO_VOICE_ID are required by the Go server; FISH_TURN_DETECTION (server_vad or agora) and PORT are optional
  - id: api.config
    summary: GET /api/get_config returns app_id, token, uid, channel_name, and agent_uid
  - id: api.lifecycle
    summary: POST /api/startAgent starts a session and returns its v3 session ID as agent_id; POST /api/stopAgent stops it by agentId
  - id: verification.make
    summary: root Make targets are the canonical setup, dev, build, test, and verification interface
---

# Build a Fish Audio Realtime voice agent with Agora (Go)

## Goal

Add a voice agent powered by Fish Audio Realtime-1 Mini to a Go application. Realtime-1 Mini is a speech-to-speech model: it hears the caller and speaks the reply, with no separate STT, LLM or TTS stage. A Go backend issues Agora tokens and starts the agent in an Agora channel through the Agora Go Agent SDK. A browser client joins the same channel over RTC, publishes the microphone, and receives transcripts and agent state over RTM.

This repo is a complete working example: a Gin backend plus a Next.js client. Fish Audio Realtime is an Early Access (EAP) provider: each start is an ephemeral session, and the SDK adds the `agora-feature: fish-audio` header for you. The `v2` branch keeps the SDK v2 version of this recipe.

## Stack and prerequisites

- Go 1.23 or newer (`server/go.mod` declares `go 1.23.0`).
- Node.js 22 or newer and pnpm for the example client (`packageManager` is `pnpm@10.23.0`). GNU Make.
- Go SDK: `github.com/AgoraIO/agora-agents-go/v3` v3.0.0. Install it in your own app:

  ```bash
  go get github.com/AgoraIO/agora-agents-go/v3@v3.0.0
  ```

- An Agora project with an App ID, an App Certificate and Conversational AI enabled ([Agora Console](https://console.agora.io/)).
- A Fish Audio API key.
- A Fish voice ID: a 32-character hex ID from the [Fish Audio](https://fish.audio) voice library, for example Reese `2321552f1b0d4120b89e59a108bfa9d7`.

## Quick start

Run the example:

```bash
agora init my-fish-agent --recipe agora-fish-audio-go
cd my-fish-agent
# add FISH_AUDIO_API_KEY and FISH_AUDIO_VOICE_ID to server/.env
make setup
make dev
```

`agora init` writes `server/.env` with the Agora App ID and certificate. Without `agora init`, clone `https://github.com/AgoraIO-Community/agora-fish-audio-go`, `cp server/.env.example server/.env`, then run `agora project env write server/.env` (or `agora quickstart env write .`) and fill in the Fish values.

| Variable | Required | Description |
| -------- | -------- | ----------- |
| `AGORA_APP_ID` | yes | Agora App ID. |
| `AGORA_APP_CERTIFICATE` | yes | Agora App Certificate. Server-side only. |
| `FISH_AUDIO_API_KEY` | yes | Fish Audio API key. Server-side only. |
| `FISH_AUDIO_VOICE_ID` | yes | Fish voice ID (32 hex characters). |
| `FISH_TURN_DETECTION` | no | `server_vad` (default) or `agora`. |
| `PORT` | no | Go backend port. Defaults to `8000`. |

The client needs `AGENT_BACKEND_URL` so Next can rewrite `/api/*` to Go; `make dev` sets it to `http://localhost:8000`. Open `http://localhost:3000` and start a conversation.

## Architecture

- [`server/main.go`](../../server/main.go): Gin routes `GET /get_config`, `POST /startAgent`, `POST /stopAgent`, CORS, and `.env` loading.
- [`server/agent.go`](../../server/agent.go): token generation, validation, the Fish agent, ephemeral session start, and stop by handle or by session ID.
- [`client/next.config.ts`](../../client/next.config.ts): rewrites `/api/*` to `AGENT_BACKEND_URL`.
- [`client/src/services/api.ts`](../../client/src/services/api.ts): browser calls to `/api/*`.
- [`client/src/components/LandingPage.tsx`](../../client/src/components/LandingPage.tsx): bootstrap, RTM login and token renewal.
- [`client/src/components/ConversationComponent.tsx`](../../client/src/components/ConversationComponent.tsx): RTC join, `AgoraVoiceAI`, transcript, metrics and microphone.

Flow:

1. The browser calls `GET /api/get_config`. Go returns `app_id`, a client token (RTC + RTM only), the user `uid`, a channel name and an `agent_uid`.
2. The browser joins RTC, logs in to RTM with the same token and user UID, subscribes to the channel, and publishes the microphone.
3. The browser calls `POST /api/startAgent`. Go builds the Fish agent and starts an ephemeral session (`POST /v1/projects/{appid}/sessions/ephemeral`). The response's `agent_id` is the v3 session ID.
4. The agent joins the channel. Transcripts and agent state reach the browser over RTM.
5. On hangup the browser calls `POST /api/stopAgent` with the `agentId`.

## How the agent is configured

### Generate RTC + RTM tokens

One client token from `GenerateClientToken` carries both RTC and RTM privileges, and nothing else: it cannot call the Conversational AI REST API. The UID must be concrete and non-zero, because RTM login is bound to it ([`server/agent.go`](../../server/agent.go)):

```go
	expiry, err := agentkit.ExpiresInHours(1)
	if err != nil {
		return nil, fmt.Errorf("resolve token expiry: %w", err)
	}

	// RTC + RTM only: the client joins the channel and reads agent events over RTM,
	// but this token cannot call the Conversational AI REST API.
	token, err := agentkit.GenerateClientToken(agentkit.GenerateClientTokenOptions{
		AppID:          s.appID,
		AppCertificate: s.certificate,
		ChannelName:    channelName,
		UID:            strconv.Itoa(userUID),
		TokenExpire:    expiry,
	})
```

The channel name must be at most 64 bytes and UIDs at most 2147483647; larger values return 400.

Create the SDK client once at startup:

```go
	// Area is optional. The default uses the global host, https://agents.api.agora.io.
	agoraClient := agentkit.NewAgoraClient(agentkit.AgoraClientOptions{
		AppID:          appID,
		AppCertificate: certificate,
	})
```

### Build and start the agent

The prompt and greeting live on the agent, not on the MLLM vendor:

```go
	return agentkit.NewAgent(
		s.sessionClient,
		agentkit.WithInstructions(adaPrompt),
		agentkit.WithGreeting(s.greeting),
		agentkit.WithRealtimeTurnDetection(s.turnDetection),
	).WithMllm(vendors.NewFishAudioRealtime(vendors.FishAudioRealtimeOptions{
		APIKey: s.fishAPIKey,
		Voice:  s.fishVoiceID,
	}))
```

Each start runs that agent once as an ephemeral session:

```go
	idleTimeout := 30
	maxDuration := 3600 // hard stop after one hour (seconds)
	log.Printf("turn_detection: %s", describeTurnDetection(s.turnDetection))

	// An ephemeral session runs this configuration once without saving it.
	session := s.agent().CreateSession(agentkit.CreateSessionOptions{
		Channel:       channelName,
		AgentUID:      strconv.Itoa(agentUID),
		RemoteUIDs:    []string{strconv.Itoa(userUID)},
		IdleTimeout:   &idleTimeout,
		MaxDuration:   &maxDuration,
		AudioScenario: "chorus", // web client → ultra-low-latency chorus profile
	})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Start returns the session ID, which /stopAgent needs.
	agentID, err := session.Start(ctx)
```

`IdleTimeout` becomes `lifecycle.idle_timeout_ms: 30000`, `MaxDuration` becomes `lifecycle.max_duration_ms: 3600000`, and `AudioScenario` becomes `transport.audio_scenario`. The transport is `{type: rtc, channel, uid (agent UID), subscribe_uids [user UID], token}`. Keep the returned `agentID` (the v3 session ID); the client needs it to stop the session. This repo also keeps the `session` in memory, keyed by that ID.

### What the SDK does for you

- It sends `vendor: openai` with the Fish URL `wss://api.fish.audio/v1/realtime` and model `realtime-1-mini`. You do not set either.
- Caller transcription is always on. The SDK sends an empty `input_audio_transcription` object, and Fish uses its own transcription model.
- It builds a `pipeline.mode: realtime` pipeline with a single `mllm` block, and sends the Fish key as `credential: {mode: byok, fields: {api_key}}`.
- It posts the start to `POST /v1/projects/{appid}/sessions/ephemeral` on the global host `https://agents.api.agora.io`. Fish Audio Realtime is an Early Access provider, so the SDK detects it and adds the `agora-feature: fish-audio` header to the start request. No headers or extra code are needed. Early Access providers run as ephemeral sessions only; the SDK rejects saving them as reusable agents.
- `Voice` is sent as the MLLM `params.voice`. `WithInstructions` sends the prompt as `agent.instructions`, and `WithGreeting` sets the greeting spoken when the agent joins.

### Turn detection

`agentkit.WithRealtimeTurnDetection` maps to the flat v3 field `pipeline.turn_detection`. `turnDetectionFromEnv` in `server/agent.go` builds it from `FISH_TURN_DETECTION`:

| `FISH_TURN_DETECTION` | `pipeline.turn_detection.type` | Behavior |
| --------------------- | ------------------------------ | -------- |
| unset or `server_vad` | `server_vad` | Fish's own semantic turn-taking. Default. |
| `agora` | `agora_vad` | Agora VAD decides turns. |

```go
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "server_vad":
		return &agentkit.RealtimeTurnDetection{Type: string(Agora.MllmTurnDetectionModeServerVad)}, nil
	case "agora":
		return &agentkit.RealtimeTurnDetection{Type: string(Agora.MllmTurnDetectionModeAgoraVad)}, nil
```

Fish ignores timing knobs such as `threshold`, `silence_duration_ms` and `prefix_padding_ms`, so send only `type`. Any other value of `FISH_TURN_DETECTION` makes the server fail to start.

### Transcripts

Caller transcripts arrive once per completed turn. Agent transcripts stream per sentence. The client uses `AgoraVoiceAI.init({ rtcEngine, rtmEngine, renderMode: TranscriptHelperMode.TEXT })` from `agora-agent-client-toolkit`, then listens for `TRANSCRIPT_UPDATED`, `AGENT_STATE_CHANGED`, `AGENT_METRICS`, `MESSAGE_ERROR` and `AGENT_ERROR`, and calls `ai.subscribeMessage(channel)`. Map speakers by the actual UIDs, not heuristics.

### Stop by session ID

`session.Stop` on the in-memory handle is tried first. If the handle is gone, for example after a restart, stop by session ID with `client.Sessions.Stop` (`POST /v1/projects/{appid}/sessions/{id}:stop`). No feature header is needed after start:

```go
func (s v3SessionStopper) Stop(ctx context.Context, sessionID string) error {
	_, err := s.client.Sessions.Stop(ctx, sessionID)
	if sessionAlreadyStopped(err) {
		return nil
	}
	return err
}
```

`sessionAlreadyStopped` treats `404` `TaskNotFound` and `409` `TaskNotRunning` / `TaskConflict` as already stopped, on both the handle and the by-ID path.

### Client side

1. Fetch `/api/get_config`, then create the RTC client (`mode: "rtc"`) and join with the token, channel and `uid`.
2. Create `new AgoraRTM.RTM(appId, uid)`, `login({ token })`, and `subscribe(channel)` before starting the agent.
3. Publish the microphone track, then call `/api/startAgent`. Mute by sending silence first, then releasing the mic (see Gotchas).
4. Initialize `AgoraVoiceAI` with the RTC and RTM clients and subscribe to the channel.
5. Renew both tokens on `token-privilege-will-expire` with separate RTC and RTM token requests.
6. On hangup, unsubscribe from `AgoraVoiceAI`, leave the channel, and call `/api/stopAgent` with the `agentId`.

## API contract

The browser calls these through Next at `/api/*`. Go serves them without the `/api` prefix.

| Endpoint | Request | Response |
| -------- | ------- | -------- |
| `GET /api/get_config?channel=&uid=` | Both optional. A missing channel gets a generated name; a `uid` of 0 or less gets a random UID. | `{ code, msg, data: { app_id, token, uid, channel_name, agent_uid } }` |
| `POST /api/startAgent` | `{ channelName, rtcUid, userUid }` | `{ code, msg, data: { agent_id, channel_name, status } }` |
| `POST /api/stopAgent` | `{ agentId }` | `{ code, msg }` |

Validation errors return 400 with `{ "detail": "..." }` (empty `channelName`, `rtcUid` or `userUid` at 0 or less, empty `agentId`, a channel over 64 bytes, or a UID over 2147483647). If the server is missing configuration, every route returns 500.

## Customize

| Change | Where |
| ------ | ----- |
| Voice | `FISH_AUDIO_VOICE_ID` in `server/.env`. It must be a Fish voice ID. |
| Persona and greeting | `adaPrompt` and `defaultGreeting` in `server/agent.go`. |
| Turn detection | `FISH_TURN_DETECTION` in `server/.env`. |
| Idle timeout, max duration, audio scenario | `CreateSessionOptions` in `server/agent.go`. |
| Request or response fields | `server/main.go`, `client/src/services/api.ts` and `client/scripts/verify-api-contracts.ts`. Change all three together. |
| UI | `client/src/components/`, `client/src/lib/conversation.ts`, `client/src/types/conversation.ts`. |

Update `server/agent_test.go` and `server/main_test.go` when you change validation or the agent options. `server/agent_test.go` runs the real SDK against a local Platform API stub (`AGORA_AGENTS_V3_BASE_URL`) and asserts the exact v3 start and stop requests.

## Verify

```bash
make fmt
make test
make build-backend
make verify-web      # doctor, API contract checks, Next build
cd server && go vet ./... && go test -count=1 ./...
```

These need no live credentials. For a live check, put real values in `server/.env`, run `make dev`, open the client, allow the microphone and speak. The agent greets you in the chosen voice, the transcript shows your turns once each and the agent's reply sentence by sentence, and ending the call stops the agent.

## Gotchas

- Do not set a custom Fish URL or model. The SDK detects Fish Audio Realtime, and adds the `agora-feature: fish-audio` header, from the default Fish URL and `realtime-1-mini`.
- `Voice` must be a Fish voice ID (32 hex characters). Do not pass a voice name or another vendor's voice ID.
- Fish Audio Realtime runs only as an ephemeral session. Do not try to save it as a reusable agent; the SDK rejects that for Early Access providers.
- Stop-by-ID uses `client.Sessions.Stop` with the session ID returned as `agent_id`. A `404` or a `409` `TaskNotRunning` / `TaskConflict` means the session is already gone or stopping.
- Keep `AGORA_APP_CERTIFICATE` and `FISH_AUDIO_API_KEY` on the server. Never put them in `client/` or `NEXT_PUBLIC_*` variables.
- Tokens: the user UID must be non-zero for RTM. Tokens last one hour in this repo; renew RTC and RTM before expiry.
- The idle timeout is 30 seconds here (`IdleTimeout` in `CreateSessionOptions`, sent as `lifecycle.idle_timeout_ms`). It is how long the session may sit idle before the service ends it, so an abandoned call ends on its own. Raise it if quiet pauses should not end the call.
- There is no STT, LLM or TTS configuration. Do not add one next to the MLLM.
- Fish ignores `silence_duration_ms` and similar timing knobs; do not send them.
- Do not add `client/app/api/**/route.ts`. Route handlers shadow the rewrites and `make verify` fails.
- `AGENT_BACKEND_URL` must be set for the client, or every `/api/*` call returns 404.
- CORS allows all origins in this demo. Restrict it before exposing the Go service publicly.
- The project must be entitled to the `fish-audio` Early Access feature. A `400` or `403` on start usually means it is not.
- Do not send the v2-only fields `enable_rtm`, `data_channel`, `enable_metrics`, `enable_error_message`, `enable_string_uid` or `expires_in`; they do not exist in the v3 API. `MaxDuration` replaces `expires_in`.
- When using server-side turn detection (`server_vad`, the default), a mute control must not stop or unpublish the mic track immediately. Send silence first (`track.setVolume(0)` for about 1.5 s), then call `track.setEnabled(false)` to release the device. Otherwise the user's turn never ends if they mute mid-sentence, because Fish never hears the pause. Clear the pending release timer on unmute and on unmount. Do not unpublish to mute. Agora VAD (`FISH_TURN_DETECTION=agora`) does not need this. See `client/src/components/ConversationComponent.tsx`:

```ts
const MUTE_RELEASE_DELAY_MS = 1500

// mute
track.setVolume(0) // still published, so silence is sent
muteReleaseTimer.current = setTimeout(() => {
  muteReleaseTimer.current = null
  track.setEnabled(false).catch((error) => {
    console.error('Failed to release microphone:', error)
  })
}, MUTE_RELEASE_DELAY_MS)

// unmute (also clear any pending release timer first)
await track.setEnabled(true)
track.setVolume(100)
```

## Related docs

- [L0 repo card](L0_repo_card.md)
- [Setup and commands](L1/01_setup.md)
- [Architecture](L1/02_architecture.md)
- [Code map](L1/03_code_map.md)
- [Conventions](L1/04_conventions.md)
- [Common workflows](L1/05_workflows.md)
- [Interfaces and events](L1/06_interfaces.md)
- [Gotchas](L1/07_gotchas.md)
- [Security](L1/08_security.md)
- [Managed agent config](L1/L2/managed_agent_config.md)
- [Session lifecycle](L1/L2/session_lifecycle.md)
- [Verification scripts](L1/L2/verification_scripts.md)
- [From-scratch bootstrap](L1/L2/from_scratch_bootstrap.md)
