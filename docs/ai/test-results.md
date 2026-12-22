# Test results

Verification record, 2026-12-14.

- Recipe: `agora-fish-audio-go`
- SDK: Go `github.com/AgoraIO/agora-agents-go/v2 v2.17.0`
- Agora CLI: 0.2.10

## Automated checks

| Command | Result |
| --- | --- |
| `make fmt` | pass |
| `make test` | pass |
| `make build-backend` | pass (`server/bin/` removed afterwards) |
| `make verify-web` | pass |
| `go vet ./...` | pass (run in `server/`) |
| `bun run lint` (in `client/`) | pass |

## Agora CLI setup

- `agora init <dir> --recipe agora-fish-audio-go` was verified against a local stand-in for the recipes catalog API (`AGORA_RECIPES_BASE_URL`). It cloned the repo, wrote `server/.env` with the Agora App ID and certificate, and kept the Fish placeholders.
- `cp server/.env.example server/.env` followed by `agora project env write server/.env` was verified on a fresh clone: it updates the Agora keys in place and keeps the Fish lines.
- `agora project env write server/.env` on a clone without an existing env file writes only the two Agora keys, so copy the example first.
- `agora quickstart env write .` was verified on a fresh clone: it seeds the env file from the example and keeps the Fish lines.

## Live session

Manual browser test on 2026-12-14 against the published SDK, with a real microphone and Fish Audio Realtime-1 Mini (`server_vad`).

- Agent start, greeting, two-way conversation, caller and agent transcripts, latency metrics and stop: passed.
- Mute during an utterance: this client uses the same mute code as the Python and Next.js recipes (silence for 1.5 s, then `setEnabled(false)`), which passed there. The Go run itself happened before that change.

## 2026-12-22: moved to SDK v3

The repo now uses `github.com/AgoraIO/agora-agents-go/v3` v3.0.0: each start is an ephemeral session (`POST /v1/projects/{appid}/sessions/ephemeral`, `agora-feature: fish-audio` added by the SDK), turn detection is sent as `pipeline.turn_detection`, and stop-by-ID uses `POST /v1/projects/{appid}/sessions/{id}:stop`. The results above were recorded against SDK v2, which the `v2` branch keeps. `server/agent_test.go` now asserts the v3 requests against a local Platform API stub.
