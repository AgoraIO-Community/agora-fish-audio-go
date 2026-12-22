# agora-fish-audio-go

A voice agent on [Fish Audio](https://fish.audio) Realtime-1 Mini, a speech-to-speech model, built with the [Agora Go Agent SDK](https://github.com/AgoraIO/agora-agents-go). A Next.js voice client talks to a Go Gin backend that issues Agora tokens and starts the agent with `vendors.NewFishAudioRealtime`. The client shows live transcripts, agent state and latency metrics over RTM.

It uses Agora Agents SDK v3 (`github.com/AgoraIO/agora-agents-go/v3`). Each start runs an ephemeral session (`POST /v1/projects/{appid}/sessions/ephemeral`) on the global host, `https://agents.api.agora.io`. Fish Audio Realtime is an Early Access provider: the SDK detects it and adds the `agora-feature: fish-audio` header to the start request, so no extra code or headers are needed. Early Access providers run as ephemeral sessions only; the SDK rejects saving them as reusable agents.

The SDK v2 version of this recipe is kept on the [`v2`](https://github.com/AgoraIO-Community/agora-fish-audio-go/tree/v2) branch.

## Prerequisites

- Go 1.23+, Node.js 22+, and [pnpm](https://pnpm.io/).
- The [Agora CLI](https://www.npmjs.com/package/agoraio-cli), for the recommended path.
- An Agora project with an App ID, an App Certificate and Conversational AI enabled ([Agora Console](https://console.agora.io/)).
- A Fish Audio API key and a Fish voice ID.

## Run with the Agora CLI

```bash
curl -fsSL https://raw.githubusercontent.com/AgoraIO/cli/main/install.sh | sh -s -- --add-to-path
agora login
agora init my-fish-agent --recipe agora-fish-audio-go
cd my-fish-agent
```

`agora init` clones this repository and writes `server/.env` with your Agora App ID and certificate. Add the Fish values to `server/.env`:

```bash
FISH_AUDIO_API_KEY=your_fish_audio_api_key
FISH_AUDIO_VOICE_ID=your_fish_voice_id
```

Then install dependencies and start both processes:

```bash
make setup
make dev
```

Open [http://localhost:3000](http://localhost:3000) and click **Start conversation**. Gin listens on `http://localhost:8000`.

## Run from a manual clone

1. `git clone https://github.com/AgoraIO-Community/agora-fish-audio-go` and `cd agora-fish-audio-go`
2. `cp server/.env.example server/.env`
3. `agora project env write server/.env` (run `agora project use <project>` first, or pass `--project <name-or-id>`), or `agora quickstart env write .`
4. Fill in `FISH_AUDIO_API_KEY` and `FISH_AUDIO_VOICE_ID` in `server/.env`.

Run `cp` first: `agora project env write` on a clone without an env file writes only the two Agora keys and no Fish lines.

Then run `make setup`, `make doctor-local` and `make dev`.

## Environment variables

Set these in `server/.env` (template: [`server/.env.example`](server/.env.example)).

| Variable | Required | Default | Description |
| -------- | :------: | ------- | ----------- |
| `AGORA_APP_ID` | yes | | Agora App ID. |
| `AGORA_APP_CERTIFICATE` | yes | | Agora App Certificate. Server-side only. |
| `FISH_AUDIO_API_KEY` | yes | | Fish Audio API key. Server-side only. |
| `FISH_AUDIO_VOICE_ID` | yes | | A 32-character hex voice ID from the [Fish Audio](https://fish.audio) voice library, for example Reese `2321552f1b0d4120b89e59a108bfa9d7`. |
| `FISH_TURN_DETECTION` | no | `server_vad` | `server_vad` uses Fish's own turn-taking. `agora` uses Agora VAD. |
| `PORT` | no | `8000` | Go backend port. |

The client needs `AGENT_BACKEND_URL` so Next rewrites `/api/*` to the Go backend. `make dev` sets it to `http://localhost:8000`. For client-only runs, see `client/.env.local.example`.

## How it works

1. The browser calls `/api/get_config`. Next rewrites it to Go, which returns the app ID, channel, user UID, agent UID and a client token from `agentkit.GenerateClientToken` (RTC + RTM only; it cannot call the REST API). Channels over 64 bytes and UIDs over 2147483647 are rejected with `400`.
2. The browser joins RTC, logs in to RTM and publishes the microphone.
3. The browser calls `/api/startAgent`. The backend builds the agent with `vendors.NewFishAudioRealtime`, sets the prompt and greeting on the agent (`agentkit.WithInstructions`, `agentkit.WithGreeting`) and starts an ephemeral session. The pipeline is `realtime` with a single `mllm` block, and the Fish key is sent as a `byok` credential. There is no separate STT, LLM or TTS stage. The response's `agent_id` is the v3 session ID.
4. Transcripts and agent state reach the browser over RTM.
5. `/api/stopAgent` ends the session through the in-memory session handle. If the handle is gone, for example after a restart, the backend stops the session by ID with `client.Sessions.Stop` (`POST /v1/projects/{appid}/sessions/{id}:stop`). A session that is already gone or stopping (`404`, or `409` `TaskNotRunning` / `TaskConflict`) counts as stopped.

See [ARCHITECTURE.md](./ARCHITECTURE.md) for the request flow and [docs/ai/RECIPE.md](./docs/ai/RECIPE.md) for a guide to adding a Fish Audio Realtime agent to your own Go app.

## Muting and turn detection

Muting sends about 1.5 s of silence before it releases the microphone. Fish's server-side turn detection (`server_vad`, the default) decides that you are done speaking from the pause it hears, and stopping the track instantly leaves the turn open, so the agent never answers if you mute mid-sentence. The delay is `MUTE_RELEASE_DELAY_MS` in [`client/src/components/ConversationComponent.tsx`](./client/src/components/ConversationComponent.tsx). Agora VAD (`FISH_TURN_DETECTION=agora`) does not depend on this.

## Verify

```bash
make fmt
make test
make build-backend
make verify-web        # doctor, API contract check, Next build
make verify-local-go   # Next rewrite to a fake Go server
cd server && go vet ./... && go test -count=1 ./...
```

## Deploy

Deploy `client/` and `server/` separately. Set `AGENT_BACKEND_URL` in the Next.js deployment to the public Go backend URL, and keep `AGORA_APP_CERTIFICATE` and `FISH_AUDIO_API_KEY` on the server. A `Dockerfile` for the backend is in the repo root.

## Troubleshooting

- **`make doctor-local` fails:** confirm Go 1.23+ and non-empty values for all four required variables in `server/.env`.
- **Frontend cannot reach the backend:** confirm the Go service is running and `AGENT_BACKEND_URL` points to it.
- **Agent does not join:** confirm Conversational AI is enabled on the project and the Fish key and voice ID are valid. A `400` or `403` on start usually means the project is not entitled to the `fish-audio` Early Access feature that Fish Audio Realtime needs.
- **Still stuck:** run `agora project doctor --deep`.

## License

[MIT](./LICENSE)
