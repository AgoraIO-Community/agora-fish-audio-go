> **When to Read This:** Load this document when you are changing the agent's prompt, voice, model selection, session options, or the Fish Realtime MLLM and preview routing on the Go side.

# Agent Config (Fish Realtime MLLM)

## Where It Lives

All agent configuration is in `server/agent.go`. The browser sends `{ channelName, rtcUid, userUid }` to `POST /startAgent`, which calls `agentService.start(...)`. That function builds an SDK-driven agent and starts a session.

## The Agent Builder Chain

`agentkit.NewAgent` takes functional options. `AdvancedFeatures` and `Parameters` are options on the agent, not on the session. The agent is a single MLLM; there are no STT, LLM, or TTS settings. Turn detection defaults to `server_vad` and can be switched to `agora_vad` with `FISH_TURN_DETECTION=agora` (see `turnDetectionFromEnv`).

```go
agent := agentkit.NewAgent(
    s.sessionClient,
    agentkit.WithAdvancedFeatures(&agentkit.AdvancedFeatures{
        EnableRtm: &enableRTM, // true
    }),
    agentkit.WithParameters(&agentkit.SessionParams{
        DataChannel:        &dataChannel,        // "rtm"
        EnableErrorMessage: &enableErrorMessage, // true
        EnableMetrics:      &enableMetrics,      // true
    }),
).WithMllm(vendors.NewFishAudioRealtime(vendors.FishAudioRealtimeOptions{
    APIKey:          s.fishAPIKey, // FISH_AUDIO_API_KEY
    Voice:           s.fishVoiceID, // FISH_AUDIO_VOICE_ID
    GreetingMessage: s.greeting,
    Messages:        []map[string]interface{}{{"role": "system", "content": adaPrompt}},
}))
```

`FishAudioRealtime` sends `vendor: openai` underneath and defaults the URL (`wss://api.fish.audio/v1/realtime`), model (`realtime-1-mini`). Caller transcripts are on by default: the SDK sends an empty `input_audio_transcription` object (required for them), Fish uses its own transcription model, and transcripts arrive once per completed turn. The SDK routes the session to the preview endpoint (`agora-feature: fish-audio`) for that vendor, model and URL; overriding them drops preview routing. `server/go.mod` replaces `agora-agents-go/v2` with the local checkout that has this routing.

## Session Options

`CreateSession` takes the `AgoraClient` as its first argument, then the session options struct. `session.Start(ctx)` is called separately and returns the `agentID`.

```go
session := agent.CreateSession(s.sessionClient, agentkit.CreateSessionOptions{
    Channel:         channelName,
    AgentUID:        strconv.Itoa(agentUID),
    RemoteUIDs:      []string{strconv.Itoa(userUID)},
    EnableStringUID: &enableStringUID,  // false
    IdleTimeout:     &idleTimeout,      // 30
    ExpiresIn:       expiresIn,
})

agentID, err := session.Start(ctx)
```

| Option            | Effect                                                                      |
| ----------------- | --------------------------------------------------------------------------- |
| `Channel`         | The RTC channel the agent joins.                                            |
| `AgentUID`        | UID the agent occupies; the backend returns this as `agent_uid` for the web client. |
| `RemoteUIDs`      | Restricts the agent to the requester's UID; prevents cross-channel sniping. |
| `EnableStringUID` | `false` keeps UIDs numeric for both RTC and RTM.                            |
| `IdleTimeout`     | Seconds of silence before the session ends.                                 |
| `ExpiresIn`       | Hard ceiling on session length, mirrors the 1-hour token.                   |

`DataChannel`, `EnableRtm`, and `EnableErrorMessage` are **not** session options — they live on the agent via `agentkit.WithAdvancedFeatures` and `agentkit.WithParameters`.

## Editing Each Surface

### Change the prompt

Edit the `adaPrompt` string constant at the top of `agent.go`; it is sent as the MLLM system message. Keep it concise.

### Change the greeting

Change `defaultGreeting` in `server/agent.go`.

### Change the voice or model

Set `FISH_AUDIO_VOICE_ID` in `server/.env` for the voice. Keep `URL` and `Model` as above to stay on the preview route.

### Session-Level Tuning

- Lower `IdleTimeout` (e.g. 15) for short demos. It is a pointer field (`&idleTimeout`).
- `DataChannel`, `EnableErrorMessage`, and `EnableMetrics` are set via `agentkit.WithParameters(&agentkit.SessionParams{...})` on the agent, not in `CreateSessionOptions`.
- Switch `DataChannel` to `"sct"` only if you are not relying on RTM transcripts or the current RTM event handlers.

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

The client stores `agent_id` in `agoraData` and later passes it to `/api/stopAgent`.

Stop is best-effort from the browser perspective: `LandingPage` catches and logs stop failures. On the server, `agentService.stop` tries `session.Stop(ctx)` on the in-memory session first (mutex-protected), then falls back to `previewStopper`, which calls `Agents.Stop` with `PreviewRequestOptions(PreviewFeatureFishAudio)` and a ConvoAI token (`AgoraClient.StopAgent` is production-only and cannot stop preview agents). A 404 is treated as already stopped.

## Verification

`server/main_test.go` exercises:

- `newAgentService` env requirement (error when `AGORA_APP_ID`, `AGORA_APP_CERTIFICATE`, `FISH_AUDIO_API_KEY`, or `FISH_AUDIO_VOICE_ID` is missing).
- `generateConfig` UID generation behavior.
- `start` / `stop` validation behavior.

`server/agent_test.go` uses a recording HTTP client to assert the Fish `mllm` body, the preview base URL, the `agora-feature: fish-audio` header on start and stop, and the 404-as-stopped stop behavior.

After editing `agent.go`, run `make fmt && make verify-backend`.

## Failure Modes

| Symptom                                              | Cause                                                                  |
| ---------------------------------------------------- | ---------------------------------------------------------------------- |
| `500 Service not properly configured`                | Missing Agora or Fish env vars in `server/.env`.       |
| Agent joins but never speaks                         | Wrong `FISH_AUDIO_API_KEY` or `FISH_AUDIO_VOICE_ID`.                    |
| Agent state stuck in `IDLE`                          | `EnableRtm` is `false` in `WithAdvancedFeatures`, or RTM subscribed before login. |
| Metrics events missing                               | `EnableMetrics` is not true, `DataChannel` is not `"rtm"`, or the service did not emit metrics. |
| Build fails: `unknown field`                         | SDK version mismatch; run `go mod tidy` and check `server/go.mod`.      |

## See Also

- [Back to Architecture](../02_architecture.md)
- [Back to Workflows](../05_workflows.md)
- [Session Lifecycle](session_lifecycle.md)
