package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/AgoraIO/agora-agents-go/v2/agentkit"
	"github.com/AgoraIO/agora-agents-go/v2/option"
)

type recordedRequest struct {
	Method  string
	URL     string
	Feature string
	Body    map[string]interface{}
}

// recordingHTTPClient captures requests (after the SDK's preview gate wrapper
// has set its header) and replies with a canned JSON body.
type recordingHTTPClient struct {
	mu       sync.Mutex
	requests []recordedRequest
	status   int
	response string
}

func (c *recordingHTTPClient) Do(req *http.Request) (*http.Response, error) {
	rec := recordedRequest{
		Method:  req.Method,
		URL:     req.URL.String(),
		Feature: req.Header.Get(agentkit.PreviewFeatureHeader),
	}
	if req.Body != nil {
		raw, _ := io.ReadAll(req.Body)
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &rec.Body)
		}
	}
	c.mu.Lock()
	c.requests = append(c.requests, rec)
	c.mu.Unlock()

	status := c.status
	if status == 0 {
		status = http.StatusOK
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(c.response)),
		Request:    req,
	}, nil
}

func newTestClient(httpClient *recordingHTTPClient) *agentkit.AgoraClient {
	return agentkit.NewAgoraClient(agentkit.AgoraClientOptions{
		Area:           option.AreaUS,
		AppID:          strings.Repeat("a", 32),
		AppCertificate: strings.Repeat("b", 32),
		HTTPClient:     httpClient,
	})
}

func setAgoraEnv(t *testing.T) {
	t.Helper()
	t.Setenv("AGORA_APP_ID", strings.Repeat("a", 32))
	t.Setenv("AGORA_APP_CERTIFICATE", strings.Repeat("b", 32))
}

func TestNewAgentServiceRequiresFishEnv(t *testing.T) {
	cases := []struct{ name, key, voice string }{
		{"missing both", "", ""},
		{"missing key", "", "voice-1"},
		{"missing voice", "key-1", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setAgoraEnv(t)
			t.Setenv("FISH_AUDIO_API_KEY", tc.key)
			t.Setenv("FISH_AUDIO_VOICE_ID", tc.voice)
			_, err := newAgentService()
			if err == nil || !strings.Contains(err.Error(), "FISH_AUDIO_API_KEY") || !strings.Contains(err.Error(), "FISH_AUDIO_VOICE_ID") {
				t.Fatalf("expected Fish env error, got %v", err)
			}
		})
	}

	setAgoraEnv(t)
	t.Setenv("FISH_AUDIO_API_KEY", "key-1")
	t.Setenv("FISH_AUDIO_VOICE_ID", "voice-1")
	svc, err := newAgentService()
	if err != nil {
		t.Fatalf("expected success with all env set, got %v", err)
	}
	if svc.fishAPIKey != "key-1" || svc.fishVoiceID != "voice-1" {
		t.Fatalf("fish settings not captured: %+v", svc)
	}
}

func TestStartSendsFishRealtimeMllmToPreviewEndpoint(t *testing.T) {
	httpClient := &recordingHTTPClient{response: `{"agent_id":"agent-xyz","create_ts":1,"status":"RUNNING"}`}
	svc := &agentService{
		appID:         strings.Repeat("a", 32),
		certificate:   strings.Repeat("b", 32),
		greeting:      "hello there",
		fishAPIKey:    "fish-key",
		fishVoiceID:   "fish-voice",
		sessionClient: newTestClient(httpClient),
		sessions:      map[string]sessionStopper{},
	}

	result, err := svc.start("room-1", 1234, 5678)
	if err != nil {
		t.Fatalf("start returned error: %v", err)
	}
	if result.AgentID != "agent-xyz" {
		t.Fatalf("unexpected agent id %q", result.AgentID)
	}
	if len(httpClient.requests) != 1 {
		t.Fatalf("expected 1 request, got %d", len(httpClient.requests))
	}
	req := httpClient.requests[0]
	if !strings.HasPrefix(req.URL, agentkit.PreviewAPIBaseURL) {
		t.Fatalf("expected preview base URL, got %s", req.URL)
	}
	if !strings.HasSuffix(req.URL, "/join") {
		t.Fatalf("expected join URL, got %s", req.URL)
	}
	if req.Feature != agentkit.PreviewFeatureFishAudio {
		t.Fatalf("expected agora-feature %q, got %q", agentkit.PreviewFeatureFishAudio, req.Feature)
	}

	props, _ := req.Body["properties"].(map[string]interface{})
	if props == nil {
		t.Fatalf("missing properties in body: %v", req.Body)
	}
	for _, k := range []string{"llm", "tts", "asr"} {
		if _, ok := props[k]; ok {
			t.Fatalf("did not expect %s block in MLLM session", k)
		}
	}
	mllm, _ := props["mllm"].(map[string]interface{})
	if mllm == nil {
		t.Fatalf("missing mllm block: %v", props)
	}
	for k, want := range map[string]string{
		"vendor":           "openai",
		"url":              "wss://api.fish.audio/v1/realtime",
		"api_key":          "fish-key",
		"greeting_message": "hello there",
	} {
		if mllm[k] != want {
			t.Fatalf("mllm.%s = %v, want %q", k, mllm[k], want)
		}
	}
	params, _ := mllm["params"].(map[string]interface{})
	if params["model"] != "realtime-1-mini" || params["voice"] != "fish-voice" {
		t.Fatalf("unexpected mllm.params: %v", params)
	}
	iat, ok := params["input_audio_transcription"].(map[string]interface{})
	if !ok || iat == nil || len(iat) != 0 {
		t.Fatalf("unexpected input_audio_transcription: %v", params["input_audio_transcription"])
	}
	msgs, _ := mllm["messages"].([]interface{})
	if len(msgs) != 1 {
		t.Fatalf("expected one system message, got %v", mllm["messages"])
	}
	msg, _ := msgs[0].(map[string]interface{})
	if msg["role"] != "system" || msg["content"] != adaPrompt {
		t.Fatalf("unexpected system message: %v", msg)
	}
	adv, _ := props["advanced_features"].(map[string]interface{})
	if adv["enable_rtm"] != true || adv["enable_mllm"] != true {
		t.Fatalf("unexpected advanced_features: %v", adv)
	}
	pr, _ := props["parameters"].(map[string]interface{})
	if pr["data_channel"] != "rtm" || pr["enable_error_message"] != true || pr["enable_metrics"] != true {
		t.Fatalf("unexpected parameters: %v", pr)
	}
}

func TestPreviewStopperUsesPreviewEndpointAndGate(t *testing.T) {
	httpClient := &recordingHTTPClient{response: `{}`}
	stopper := previewStopper{client: newTestClient(httpClient)}

	if err := stopper.StopAgent(context.Background(), "agent-9"); err != nil {
		t.Fatalf("StopAgent returned error: %v", err)
	}
	if len(httpClient.requests) != 1 {
		t.Fatalf("expected 1 request, got %d", len(httpClient.requests))
	}
	req := httpClient.requests[0]
	if !strings.HasPrefix(req.URL, agentkit.PreviewAPIBaseURL) || !strings.HasSuffix(req.URL, "/agents/agent-9/leave") {
		t.Fatalf("unexpected stop URL %s", req.URL)
	}
	if req.Feature != agentkit.PreviewFeatureFishAudio {
		t.Fatalf("expected agora-feature %q, got %q", agentkit.PreviewFeatureFishAudio, req.Feature)
	}
}

func TestPreviewStopperTreatsNotFoundAsStopped(t *testing.T) {
	httpClient := &recordingHTTPClient{status: http.StatusNotFound, response: `{"reason":"NotFound"}`}
	stopper := previewStopper{client: newTestClient(httpClient)}
	if err := stopper.StopAgent(context.Background(), "gone"); err != nil {
		t.Fatalf("expected 404 to be treated as stopped, got %v", err)
	}
}

// startAndGetMllm starts an agent from a service built by newAgentService and
// returns the serialized mllm block of the request body.
func startAndGetMllm(t *testing.T) map[string]interface{} {
	t.Helper()
	httpClient := &recordingHTTPClient{response: `{"agent_id":"agent-xyz","create_ts":1,"status":"RUNNING"}`}
	setAgoraEnv(t)
	t.Setenv("FISH_AUDIO_API_KEY", "fish-key")
	t.Setenv("FISH_AUDIO_VOICE_ID", "fish-voice")
	svc, err := newAgentService()
	if err != nil {
		t.Fatalf("newAgentService: %v", err)
	}
	svc.sessionClient = newTestClient(httpClient)
	if _, err := svc.start("room-1", 1234, 5678); err != nil {
		t.Fatalf("start: %v", err)
	}
	props, _ := httpClient.requests[0].Body["properties"].(map[string]interface{})
	mllm, _ := props["mllm"].(map[string]interface{})
	if mllm == nil {
		t.Fatalf("missing mllm block: %v", props)
	}
	return mllm
}

func TestTurnDetectionDefaultsToServerVad(t *testing.T) {
	for _, v := range []string{"", "   "} {
		t.Setenv("FISH_TURN_DETECTION", v)
		mllm := startAndGetMllm(t)
		got, _ := json.Marshal(mllm["turn_detection"])
		if string(got) != `{"mode":"server_vad"}` {
			t.Fatalf("expected default server_vad for %q, got %s", v, got)
		}
	}
}

func TestTurnDetectionAgora(t *testing.T) {
	t.Setenv("FISH_TURN_DETECTION", "agora")
	mllm := startAndGetMllm(t)
	got, _ := json.Marshal(mllm["turn_detection"])
	if string(got) != `{"mode":"agora_vad"}` {
		t.Fatalf("unexpected turn_detection: %s", got)
	}
}

func TestTurnDetectionServerVad(t *testing.T) {
	// Fish documents no server_vad params that apply, so no config is sent and
	// the (undocumented-for-Fish) FISH_VAD_* style overrides are not read.
	t.Setenv("FISH_TURN_DETECTION", " Server_VAD ")
	t.Setenv("FISH_VAD_SILENCE_DURATION_MS", "900")
	mllm := startAndGetMllm(t)
	got, _ := json.Marshal(mllm["turn_detection"])
	if string(got) != `{"mode":"server_vad"}` {
		t.Fatalf("unexpected turn_detection: %s", got)
	}
}

func TestTurnDetectionInvalidValueIsStartupError(t *testing.T) {
	setAgoraEnv(t)
	t.Setenv("FISH_AUDIO_API_KEY", "key-1")
	t.Setenv("FISH_AUDIO_VOICE_ID", "voice-1")
	t.Setenv("FISH_TURN_DETECTION", "semantic_vad")
	_, err := newAgentService()
	if err == nil || !strings.Contains(err.Error(), "FISH_TURN_DETECTION") {
		t.Fatalf("expected FISH_TURN_DETECTION error, got %v", err)
	}
}
