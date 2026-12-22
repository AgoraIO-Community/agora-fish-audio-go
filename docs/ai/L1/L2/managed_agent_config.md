> **When to Read This:** Load this document when you are changing the agent's prompt, voice, model selection, session options, or the Fish Realtime MLLM and Early Access session handling on the Go side.

# Agent Config (Fish Realtime MLLM)

## Where It Lives

All agent configuration is in `server/agent.go`. The browser sends `{ channelName, rtcUid, userUid }` to `POST /startAgent`, which calls `agentService.start(...)`. That function validates the request, builds the agent with `agent()`, and starts an ephemeral session.

## The Agent Builder Chain

`agentkit.NewAgent` takes functional options. The prompt, greeting and turn detection are options on the agent (`WithInstructions`, `WithGreeting`, `WithRealtimeTurnDetection`), not on the MLLM vendor. The agent is a single MLLM in a `pipeline.mode: realtime` pipeline; there are no STT, LLM, or TTS settings. Turn detection defaults to `server_vad` and can be switched to `agora_vad` with `FISH_TURN_DETECTION=agora` (see `turnDetectionFromEnv`); it is sent in the flat v3 shape `pipeline.turn_detection: {"type": "server_vad"}`.

```go
func (s *agentService) agent() *agentkit.Agent {
	// FishAudioRealtime fills in the Fish URL, model and input transcription,
	// and sends `vendor: openai` under the hood. Fish Realtime is an early
	// access provider: the SDK runs it as an ephemeral session and adds the
	// `agora-feature: fish-audio` header to the start request.
	return agentkit.NewAgent(
		s.sessionClient,
		agentkit.WithInstructions(adaPrompt),
		agentkit.WithGreeting(s.greeting),
		agentkit.WithRealtimeTurnDetection(s.turnDetection),
	).WithMllm(vendors.NewFishAudioRealtime(vendors.FishAudioRealtimeOptions{
		APIKey: s.fishAPIKey,
		Voice:  s.fishVoiceID,
	}))
}
```

`FishAudioRealtime` sends `vendor: openai` underneath and defaults the URL (`wss://api.fish.audio/v1/realtime`), model (`realtime-1-mini`). `APIKey` (`FISH_AUDIO_API_KEY`) is sent as `credential: {mode: byok, fields: {api_key}}`; `Voice` (`FISH_AUDIO_VOICE_ID`) goes in `mllm.params.voice`. Caller transcripts are on by default: the SDK sends an empty `input_audio_transcription` object (required for them), Fish uses its own transcription model, and transcripts arrive once per completed turn. Fish Audio Realtime is an Early Access provider: the SDK detects it from that vendor, model and URL and adds `agora-feature: fish-audio` to the start request, so keep them on the SDK defaults. Early Access providers run as ephemeral sessions only; the SDK rejects saving them as reusable agents. This needs `github.com/AgoraIO/agora-agents-go/v3` v3.0.0, which `server/go.mod` requires. The client uses the global host `https://agents.api.agora.io`; no `Area` is set.

## Session Options

`agent().CreateSession(...)` takes the session options struct. `session.Start(ctx)` is called separately, posts `POST /v1/projects/{appid}/sessions/ephemeral`, and returns the session ID, which the backend returns as `agent_id`.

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

| Option          | Wire field                       | Effect                                                                      |
| --------------- | -------------------------------- | --------------------------------------------------------------------------- |
| `Channel`       | `transport.channel`              | The RTC channel the agent joins (at most 64 bytes).                         |
| `AgentUID`      | `transport.uid`                  | UID the agent occupies; the backend returns this as `agent_uid` for the web client. |
| `RemoteUIDs`    | `transport.subscribe_uids`       | Restricts the agent to the requester's UID; prevents cross-channel sniping. |
| `IdleTimeout`   | `lifecycle.idle_timeout_ms` (30000) | Seconds of silence before the session ends.                              |
| `MaxDuration`   | `lifecycle.max_duration_ms` (3600000) | Hard ceiling on session length in seconds, mirrors the 1-hour token. Replaces v2 `expires_in`. |
| `AudioScenario` | `transport.audio_scenario`       | `"chorus"`, the ultra-low-latency profile for the web client.               |

The transport is `{type: rtc, channel, uid, subscribe_uids, token}`. The v2-only fields `enable_rtm`, `data_channel`, `enable_metrics`, `enable_error_message`, `enable_string_uid` and `expires_in` do not exist in v3 and are not sent.

## Editing Each Surface

### Change the prompt

Edit the `adaPrompt` string constant at the top of `agent.go`; `agentkit.WithInstructions` sends it as `agent.instructions`. Keep it concise.

### Change the greeting

Change `defaultGreeting` in `server/agent.go`; `agentkit.WithGreeting` sends it as `agent.greeting`.

### Change the voice or model

Set `FISH_AUDIO_VOICE_ID` in `server/.env` for the voice. Keep `URL` and `Model` on the SDK defaults so the SDK still detects Fish Audio Realtime and adds the `fish-audio` feature header.

### Session-Level Tuning

- Lower `IdleTimeout` (e.g. 15) for short demos. It is a pointer field (`&idleTimeout`).
- `MaxDuration` is also a pointer field, in seconds (`&maxDuration`).

## Response Contract

`startAgent` returns:

```json
{
  "code": 0,
  "msg": "success",
  "data": {
    "agent_id": "string",
    "channel_name": "string",
    "status": "started"
  }
}
```

`agent_id` carries the v3 session ID. The client stores it in `agoraData` and later passes it to `/api/stopAgent`.

Stop is best-effort from the browser perspective: `LandingPage` catches and logs stop failures. On the server, `agentService.stop` tries `session.Stop(ctx)` on the in-memory session handle first (mutex-protected), then, if there is no handle or the handle fails with anything other than "already stopped", falls back to `v3SessionStopper`, which calls `client.Sessions.Stop(ctx, sessionID)` (`POST /v1/projects/{appid}/sessions/{id}:stop`). No feature header is needed after start. `sessionAlreadyStopped` treats `404` `TaskNotFound` and `409` `TaskNotRunning` / `TaskConflict` as already stopped.

## Verification

`server/main_test.go` exercises:

- `newAgentService` env requirement (error when `AGORA_APP_ID`, `AGORA_APP_CERTIFICATE`, `FISH_AUDIO_API_KEY`, or `FISH_AUDIO_VOICE_ID` is missing).
- `generateConfig` UID generation behavior.
- `start` / `stop` validation behavior.

`server/agent_test.go` runs the real SDK against a local Platform API stub (an `httptest` server reached through `AGORA_AGENTS_V3_BASE_URL`) and asserts the exact v3 request: the ephemeral path, the `agora-feature: fish-audio` header, `agent.instructions` / `agent.greeting`, `pipeline.mode: realtime` with a single `mllm` block (`vendor: openai`, Fish URL and model, `byok` credential, `params.voice`, empty `input_audio_transcription`), `pipeline.turn_detection` (`server_vad` default, `agora_vad`, invalid value fails at startup), lifecycle, transport, no v2 fields, and the `:stop` calls (handle, by ID, already stopped). It also covers `sessionAlreadyStopped`, a real `500` stop failure, and the 64-byte / 2147483647 limits.

After editing `agent.go`, run `make fmt && make verify-backend`.

## Failure Modes

| Symptom                                              | Cause                                                                  |
| ---------------------------------------------------- | ---------------------------------------------------------------------- |
| `500 Service not properly configured`                | Missing Agora or Fish env vars in `server/.env`.       |
| Agent joins but never speaks                         | Wrong `FISH_AUDIO_API_KEY` or `FISH_AUDIO_VOICE_ID`.                    |
| `400` / `403` on start                               | The project is not entitled to the `fish-audio` Early Access feature, or the channel / UIDs exceed the v3 limits. |
| Agent state stuck in `IDLE`                          | RTM subscribed before login. |
| Build fails: `unknown field`                         | SDK version mismatch; run `go mod tidy` and check `server/go.mod`.      |

## See Also

- [Back to Architecture](../02_architecture.md)
- [Back to Workflows](../05_workflows.md)
- [Session Lifecycle](session_lifecycle.md)
