package main

import (
	"context"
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

	Agora "github.com/AgoraIO/agora-agents-go/v2"
	"github.com/AgoraIO/agora-agents-go/v2/agentkit"
	"github.com/AgoraIO/agora-agents-go/v2/agentkit/vendors"
	"github.com/AgoraIO/agora-agents-go/v2/core"
	"github.com/AgoraIO/agora-agents-go/v2/option"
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

type agentService struct {
	appID       string
	certificate string
	greeting    string
	fishAPIKey  string
	fishVoiceID string
	// turnDetection defaults to server_vad (Fish's own turn detection); set
	// FISH_TURN_DETECTION=agora for Agora VAD.
	turnDetection *Agora.MllmTurnDetection
	sessionClient *agentkit.AgoraClient
	stopClient    agentStopper

	mu       sync.Mutex
	sessions map[string]sessionStopper
}

type agentStopper interface {
	StopAgent(ctx context.Context, agentID string) error
}

type sessionStopper interface {
	Stop(ctx context.Context) error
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

	agoraClient := agentkit.NewAgoraClient(agentkit.AgoraClientOptions{
		Area:           option.AreaUS,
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
		stopClient:    previewStopper{client: agoraClient},
		sessions:      make(map[string]sessionStopper),
	}, nil
}

func (s *agentService) generateConfig(channel string, uid int) (*configData, error) {
	userUID := uid
	if userUID <= 0 {
		userUID = randomInt(1000, 9999999)
	}

	channelName := strings.TrimSpace(channel)
	if channelName == "" {
		channelName = generateChannelName()
	}

	agentUID := randomInt(10000000, 99999999)
	expiry, err := agentkit.ExpiresInHours(1)
	if err != nil {
		return nil, fmt.Errorf("resolve token expiry: %w", err)
	}

	token, err := agentkit.GenerateConvoAIToken(agentkit.GenerateConvoAITokenOptions{
		AppID:          s.appID,
		AppCertificate: s.certificate,
		ChannelName:    channelName,
		UID:            userUID,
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

	expiresIn, err := agentkit.ExpiresInHours(1)
	if err != nil {
		return nil, fmt.Errorf("resolve session expiry: %w", err)
	}

	enableRTM := true
	enableErrorMessage := true
	enableMetrics := true
	dataChannel := agentkit.ParametersDataChannel("rtm")
	enableStringUID := false
	idleTimeout := 30

	// Fish Realtime-1 Mini is a speech-to-speech MLLM. FishAudioRealtime fills in
	// the Fish URL, model and input transcription, and sends `vendor: openai`
	// under the hood. The SDK routes the session to the Conversational AI
	// preview endpoint (agora-feature: fish-audio) for that URL and model.
	agent := agentkit.NewAgent(
		s.sessionClient,
		// RTM delivers transcripts, agent state, metrics and errors to the browser.
		agentkit.WithAdvancedFeatures(&agentkit.AdvancedFeatures{
			EnableRtm: &enableRTM,
		}),
		agentkit.WithParameters(&agentkit.SessionParams{
			DataChannel:        &dataChannel,
			EnableErrorMessage: &enableErrorMessage,
			EnableMetrics:      &enableMetrics,
		}),
	).WithMllm(vendors.NewFishAudioRealtime(vendors.FishAudioRealtimeOptions{
		APIKey:          s.fishAPIKey,
		Voice:           s.fishVoiceID,
		GreetingMessage: s.greeting,
		Messages: []map[string]interface{}{
			{"role": "system", "content": adaPrompt},
		},
		TurnDetection: s.turnDetection,
	}))
	log.Printf("turn_detection: %s", describeTurnDetection(s.turnDetection))

	session := agent.CreateSession(agentkit.CreateSessionOptions{
		Channel:         channelName,
		AgentUID:        strconv.Itoa(agentUID),
		RemoteUIDs:      []string{strconv.Itoa(userUID)},
		EnableStringUID: &enableStringUID,
		IdleTimeout:     &idleTimeout,
		ExpiresIn:       expiresIn,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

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

		if err := session.Stop(ctx); err == nil {
			return nil
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := s.stopClient.StopAgent(ctx, agentID); err != nil {
		return fmt.Errorf("stop agent: %w", err)
	}

	return nil
}

// previewStopper stops an agent by ID through the Fish Audio preview route.
// AgoraClient.StopAgent always targets the production endpoint, which does not
// know about preview agents, so the fallback path (for example after a server
// restart drops the in-memory session) must carry the preview request options.
type previewStopper struct {
	client *agentkit.AgoraClient
}

func (p previewStopper) StopAgent(ctx context.Context, agentID string) error {
	token, err := agentkit.GenerateConvoAIToken(agentkit.GenerateConvoAITokenOptions{
		AppID:          p.client.AppID(),
		AppCertificate: p.client.AppCertificate(),
		ChannelName:    "stop",
		UID:            0,
	})
	if err != nil {
		return fmt.Errorf("generate stop token: %w", err)
	}
	opts := append([]option.RequestOption{option.WithToken(token)},
		p.client.PreviewRequestOptions(agentkit.PreviewFeatureFishAudio)...)
	err = p.client.Agents.Stop(ctx, &Agora.StopAgentsRequest{Appid: p.client.AppID(), AgentID: agentID}, opts...)
	var apiErr *core.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
		return nil // already stopped
	}
	return err
}

// turnDetectionFromEnv maps FISH_TURN_DETECTION to mllm.turn_detection.
//
//	""         -> {mode: server_vad} (default; Fish's own turn detection)
//	server_vad -> {mode: server_vad}
//	agora      -> {mode: agora_vad}
//
// Fish Realtime documents no server_vad_config parameters that apply (it always
// uses its own semantic turn detection and ignores threshold,
// silence_duration_ms and prefix_padding_ms), so no server_vad_config is sent.
func turnDetectionFromEnv(raw string) (*Agora.MllmTurnDetection, error) {
	var mode Agora.MllmTurnDetectionMode
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "server_vad":
		mode = Agora.MllmTurnDetectionModeServerVad
	case "agora":
		mode = Agora.MllmTurnDetectionModeAgoraVad
	default:
		return nil, fmt.Errorf("invalid FISH_TURN_DETECTION %q: must be \"agora\" or \"server_vad\" (or unset)", strings.TrimSpace(raw))
	}
	return &Agora.MllmTurnDetection{Mode: &mode}, nil
}

func describeTurnDetection(td *Agora.MllmTurnDetection) string {
	if td == nil || td.Mode == nil {
		return "none (not sent)"
	}
	return fmt.Sprintf("%s {}", string(*td.Mode))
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

func intPtr(value int) *int {
	return &value
}

func float64Ptr(value float64) *float64 {
	return &value
}
