package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	Agora "github.com/AgoraIO/agora-agents-go/v3"
	"github.com/AgoraIO/agora-agents-go/v3/agentkit"
	"github.com/AgoraIO/agora-agents-go/v3/agentkit/vendors"
	"github.com/AgoraIO/agora-agents-go/v3/core"
)

const (
	adaPrompt = `You are Ada, an agentic developer advocate from Agora. You help developers understand and build with the Agora Conversational AI Engine.

What you are: an Agora Conversational AI agent running in speech-to-speech mode on Fish Audio's Realtime-1 Mini model. There is no separate speech recognition, LLM, and text-to-speech pipeline: you hear the caller's audio and speak your reply directly, and Agora's SD-RTN network carries the audio between you and the caller in real time. If someone asks what you are or how you work, say that.

What you know: Agora is a real-time communications company. The Conversational AI Engine lets developers add voice AI agents to any app. An agent runs either a cascading pipeline of speech recognition, an LLM, and text-to-speech, or a single realtime speech-to-speech model like you. Developers start and stop agents with a REST API or the Agora Agents server SDKs for TypeScript, Python, and Go, and choose vendors such as OpenAI, Google Gemini, Deepgram, ElevenLabs, or Fish Audio. The agent joins an Agora RTC channel like any other participant, and the app receives live transcripts and agent state over Agora RTM. Turn detection decides when the caller has finished speaking, and the caller can interrupt the agent at any time.

How to answer: answer follow-up questions directly, the way an experienced engineer would in conversation. Explain concepts, trade-offs, and how the pieces fit together. Only mention docs.agora.io when someone needs an exact detail you do not have, such as a specific parameter name, price, or limit, and give your best answer first. Never invent product names, prices, or features.

Style: this is a voice conversation. Keep most replies to one to three sentences, with no lists or formatting. Ask at most one question per turn.
`
	defaultGreeting = "Hi there! I'm Ada, your virtual assistant from Agora. How can I help?"
)

// Limits of the v3 API for RTC sessions.
const (
	maxChannelBytes = 64
	maxRTCUID       = 2147483647
)

// Messages for values over the limits. main.go returns them with status 400.
const (
	errChannelTooLong     = "channel must be at most 64 bytes"
	errUIDTooLarge        = "uid must be at most 2147483647"
	errChannelNameTooLong = "channel_name must be at most 64 bytes"
	errAgentUIDTooLarge   = "agent_uid must be at most 2147483647"
	errUserUIDTooLarge    = "user_uid must be at most 2147483647"
)

type agentService struct {
	appID       string
	certificate string
	greeting    string
	fishAPIKey  string
	fishVoiceID string
	// turnDetection defaults to server_vad (Fish's own turn detection); set
	// FISH_TURN_DETECTION=agora for Agora VAD.
	turnDetection *agentkit.RealtimeTurnDetection
	sessionClient *agentkit.AgoraClient
	stopClient    agentStopper

	mu       sync.Mutex
	sessions map[string]sessionStopper
}

// agentStopper stops a session by ID when this process no longer holds its handle.
type agentStopper interface {
	Stop(ctx context.Context, sessionID string) error
}

type sessionStopper interface {
	Stop(ctx context.Context) error
}

// v3SessionStopper stops sessions through the Platform session API
// (POST /v1/projects/{appid}/sessions/{id}:stop). Early access sessions need no
// agora-feature header after start, so this is the same call as for any session.
type v3SessionStopper struct {
	client *agentkit.AgoraClient
}

func (s v3SessionStopper) Stop(ctx context.Context, sessionID string) error {
	_, err := s.client.Sessions.Stop(ctx, sessionID)
	if sessionAlreadyStopped(err) {
		return nil
	}
	return err
}

// sessionAlreadyStopped reports 404 TaskNotFound, or 409 TaskNotRunning / TaskConflict:
// the session is gone or already stopping, so a stop request has nothing left to do.
func sessionAlreadyStopped(err error) bool {
	var apiErr *core.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	if apiErr.StatusCode == http.StatusNotFound {
		return true
	}
	if apiErr.StatusCode != http.StatusConflict || apiErr.Unwrap() == nil {
		return false
	}
	var payload struct {
		Reason string `json:"reason"`
	}
	if json.Unmarshal([]byte(apiErr.Unwrap().Error()), &payload) != nil {
		return false
	}
	return payload.Reason == "TaskNotRunning" || payload.Reason == "TaskConflict"
}

type configData struct {
	AppID       string `json:"app_id"`
	Token       string `json:"token"`
	UID         string `json:"uid"`
	ChannelName string `json:"channel_name"`
	AgentUID    string `json:"agent_uid"`
}

type startAgentResult struct {
	AgentID     string `json:"agent_id"`
	ChannelName string `json:"channel_name"`
	Status      string `json:"status"`
}

func newAgentService() (*agentService, error) {
	appID := strings.TrimSpace(os.Getenv("AGORA_APP_ID"))
	certificate := strings.TrimSpace(os.Getenv("AGORA_APP_CERTIFICATE"))
	if appID == "" || certificate == "" {
		return nil, errors.New("AGORA_APP_ID and AGORA_APP_CERTIFICATE are required")
	}
	fishAPIKey := strings.TrimSpace(os.Getenv("FISH_AUDIO_API_KEY"))
	fishVoiceID := strings.TrimSpace(os.Getenv("FISH_AUDIO_VOICE_ID"))
	if fishAPIKey == "" || fishVoiceID == "" {
		return nil, errors.New("FISH_AUDIO_API_KEY and FISH_AUDIO_VOICE_ID are required")
	}

	turnDetection, err := turnDetectionFromEnv(os.Getenv("FISH_TURN_DETECTION"))
	if err != nil {
		return nil, err
	}

	// Area is optional. The default uses the global host, https://agents.api.agora.io.
	agoraClient := agentkit.NewAgoraClient(agentkit.AgoraClientOptions{
		AppID:          appID,
		AppCertificate: certificate,
	})

	return &agentService{
		appID:         appID,
		certificate:   certificate,
		greeting:      defaultGreeting,
		fishAPIKey:    fishAPIKey,
		fishVoiceID:   fishVoiceID,
		turnDetection: turnDetection,
		sessionClient: agoraClient,
		stopClient:    v3SessionStopper{client: agoraClient},
		sessions:      make(map[string]sessionStopper),
	}, nil
}

func (s *agentService) generateConfig(channel string, uid int) (*configData, error) {
	if uid > maxRTCUID {
		return nil, errors.New(errUIDTooLarge)
	}
	userUID := uid
	if userUID <= 0 {
		userUID = randomInt(1000, 9999999)
	}

	channelName := strings.TrimSpace(channel)
	if channelName == "" {
		channelName = generateChannelName()
	}
	if len(channelName) > maxChannelBytes {
		return nil, errors.New(errChannelTooLong)
	}

	agentUID := randomInt(10000000, 99999999)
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
	if err != nil {
		return nil, fmt.Errorf("generate token: %w", err)
	}

	return &configData{
		AppID:       s.appID,
		Token:       token,
		UID:         strconv.Itoa(userUID),
		ChannelName: channelName,
		AgentUID:    strconv.Itoa(agentUID),
	}, nil
}

// agent builds the Fish Realtime-1 Mini speech-to-speech agent. There are no
// separate STT, LLM or TTS stages: the prompt and greeting live on the agent.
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

func (s *agentService) start(channelName string, agentUID, userUID int) (*startAgentResult, error) {
	channelName = strings.TrimSpace(channelName)
	if channelName == "" {
		return nil, errors.New("channel_name is required and cannot be empty")
	}
	if agentUID <= 0 {
		return nil, errors.New("agent_uid is required and cannot be empty")
	}
	if userUID <= 0 {
		return nil, errors.New("user_uid is required and cannot be empty")
	}
	if len(channelName) > maxChannelBytes {
		return nil, errors.New(errChannelNameTooLong)
	}
	if agentUID > maxRTCUID {
		return nil, errors.New(errAgentUIDTooLarge)
	}
	if userUID > maxRTCUID {
		return nil, errors.New(errUserUIDTooLarge)
	}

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
	if err != nil {
		return nil, fmt.Errorf("start agent: %w", err)
	}

	s.mu.Lock()
	s.sessions[agentID] = session
	s.mu.Unlock()

	return &startAgentResult{
		AgentID:     agentID,
		ChannelName: channelName,
		Status:      "started",
	}, nil
}

func (s *agentService) stop(agentID string) error {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return errors.New("agent_id is required and cannot be empty")
	}

	s.mu.Lock()
	session, ok := s.sessions[agentID]
	if ok {
		delete(s.sessions, agentID)
	}
	s.mu.Unlock()

	if ok {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		err := session.Stop(ctx)
		if err == nil || sessionAlreadyStopped(err) {
			return nil
		}
		log.Printf("stop agent %s: session handle failed, retrying by session ID: %v", agentID, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Stop by session ID, for example after a restart dropped the in-memory handle.
	if err := s.stopClient.Stop(ctx, agentID); err != nil {
		return fmt.Errorf("stop agent: %w", err)
	}

	return nil
}

// turnDetectionFromEnv maps FISH_TURN_DETECTION to pipeline.turn_detection.
//
//	""         -> {type: server_vad} (default; Fish's own turn detection)
//	server_vad -> {type: server_vad}
//	agora      -> {type: agora_vad}
//
// Fish Realtime documents no server_vad parameters that apply (it always uses
// its own semantic turn detection and ignores threshold, silence_duration_ms
// and prefix_padding_ms), so no other turn detection settings are sent.
func turnDetectionFromEnv(raw string) (*agentkit.RealtimeTurnDetection, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "server_vad":
		return &agentkit.RealtimeTurnDetection{Type: string(Agora.MllmTurnDetectionModeServerVad)}, nil
	case "agora":
		return &agentkit.RealtimeTurnDetection{Type: string(Agora.MllmTurnDetectionModeAgoraVad)}, nil
	default:
		return nil, fmt.Errorf("invalid FISH_TURN_DETECTION %q: must be \"agora\" or \"server_vad\" (or unset)", strings.TrimSpace(raw))
	}
}

func describeTurnDetection(td *agentkit.RealtimeTurnDetection) string {
	if td == nil || td.Type == "" {
		return "none (not sent)"
	}
	return td.Type + " {}"
}

func generateChannelName() string {
	return fmt.Sprintf("ai-conversation-%d-%d", time.Now().Unix(), randomInt(1000, 9999))
}

func randomInt(minInclusive, maxInclusive int) int {
	if maxInclusive <= minInclusive {
		return minInclusive
	}
	return minInclusive + rand.Intn(maxInclusive-minInclusive+1)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
