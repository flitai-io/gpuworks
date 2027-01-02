package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

type realtimeSession struct {
	bridge *omniBridge
	client *websocket.Conn

	sendMu      sync.Mutex
	backendMu   sync.Mutex
	backend     *websocket.Conn
	backendDone chan struct{}

	sid   string
	model string

	bufMu       sync.Mutex
	pcmBuf      []float32
	latestFrame string
	unitSeq     int

	// stateMu protects session config (inputHz, instructions, useTTS) and all
	// response/speaking/tail-pumping state shared between the client reader,
	// backend pump, tail silence pump, and finalize timer.
	stateMu        sync.Mutex
	inputHz        int
	instructions   string
	useTTS         bool
	speaking       bool
	listenPending  bool
	audioSeen      bool
	finishTimer    *time.Timer
	respID         string
	itemID         string
	responseActive bool
	cancelDraining bool
	tailUnitsLeft  int
	tailPumping    bool
	unitCh         chan struct{}
}

func (b *omniBridge) handleRealtime(w http.ResponseWriter, r *http.Request) {
	if isSemanticV5Request(r) {
		b.handleSemanticV5(w, r)
		return
	}
	if !b.isReady() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": map[string]any{"message": "backend still loading", "type": "server_error"},
		})
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // Allow browser Origins (GPUWorks Realtime Playground)
	})
	if err != nil {
		log.Printf("realtime accept error: %v", err)
		return
	}
	conn.SetReadLimit(32 * 1024 * 1024)
	defer func() { _ = conn.CloseNow() }()

	// llama-omni-server serves one active omni session at a time.
	if !b.tryAcquireSession() {
		_ = conn.Close(websocket.StatusTryAgainLater, "another omni session is active")
		return
	}
	defer b.releaseSession()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	s := &realtimeSession{
		bridge:  b,
		client:  conn,
		sid:     newID("sess"),
		model:   b.servedModel,
		inputHz: omniOutputRate, // OpenAI Realtime default PCM16 is 24 kHz
		useTTS:  true,
		respID:  newID("resp"),
		itemID:  newID("item"),
		unitCh:  make(chan struct{}, 16),
	}
	defer s.closeBackend()

	if err := s.sendClient(ctx, map[string]any{
		"type": "session.created",
		"session": map[string]any{
			"id":                  s.sid,
			"model":               s.model,
			"modalities":          []string{"audio", "text"},
			"input_audio_format":  "pcm16",
			"output_audio_format": "pcm16",
		},
	}); err != nil {
		return
	}

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var ev map[string]any
		if err := json.Unmarshal(data, &ev); err != nil {
			continue
		}
		evType, _ := ev["type"].(string)
		switch evType {
		case "session.update":
			s.handleSessionUpdate(ctx, ev)
		case "input_audio_buffer.append":
			s.handleAudioAppend(ctx, ev)
		case "input_audio_buffer.commit":
			s.handleAudioCommit(ctx)
		case "input_audio_buffer.clear":
			s.bufMu.Lock()
			s.pcmBuf = nil
			s.bufMu.Unlock()
			_ = s.sendClient(ctx, map[string]any{"type": "input_audio_buffer.cleared"})
		case "input_video_frame":
			if frame, _ := ev["image"].(string); frame != "" {
				s.bufMu.Lock()
				s.latestFrame = stripDataURL(frame)
				s.bufMu.Unlock()
			}
		case "response.create":
			if !s.handleResponseCreate(ctx) {
				return
			}
		case "response.cancel":
			s.handleResponseCancel(ctx)
		}
	}
}

func (s *realtimeSession) handleSessionUpdate(ctx context.Context, ev map[string]any) {
	sess, _ := ev["session"].(map[string]any)
	var (
		reinitNeeded bool
		useTTS       bool
	)
	s.stateMu.Lock()
	if sess != nil {
		if sr, ok := asInt(sess["input_sample_rate"]); ok && sr >= 8000 && sr <= 48000 {
			s.inputHz = sr
		}
		if inst, ok := sess["instructions"].(string); ok {
			trimmed := strings.TrimSpace(inst)
			if trimmed != "" && trimmed != s.instructions {
				s.instructions = trimmed
				if !s.speaking {
					reinitNeeded = true
				}
			}
		}
		if mods, ok := sess["modalities"].([]any); ok && len(mods) > 0 {
			hasAudio := false
			for _, m := range mods {
				if str, _ := m.(string); str == "audio" {
					hasAudio = true
				}
			}
			if hasAudio != s.useTTS {
				s.useTTS = hasAudio
				if !s.speaking {
					reinitNeeded = true
				}
			}
		}
	}
	useTTS = s.useTTS
	s.stateMu.Unlock()

	if reinitNeeded {
		s.closeBackend()
	}
	if err := s.ensureBackend(ctx); err != nil {
		_ = s.sendError(ctx, err.Error())
		return
	}
	modalities := []string{"text"}
	if useTTS {
		modalities = []string{"audio", "text"}
	}
	ack := map[string]any{
		"type": "session.updated",
		"session": map[string]any{
			"id":                  s.sid,
			"model":               s.model,
			"modalities":          modalities,
			"input_audio_format":  "pcm16",
			"output_audio_format": "pcm16",
		},
	}
	if evID, ok := ev["event_id"]; ok {
		ack["event_id"] = evID
	}
	_ = s.sendClient(ctx, ack)
}

func (s *realtimeSession) handleAudioAppend(ctx context.Context, ev map[string]any) {
	audioB64, _ := ev["audio"].(string)
	if audioB64 == "" {
		return
	}
	if err := s.ensureBackend(ctx); err != nil {
		_ = s.sendError(ctx, err.Error())
		return
	}
	raw, err := base64.StdEncoding.DecodeString(stripDataURL(audioB64))
	if err != nil || len(raw) < 2 {
		return
	}
	s.stateMu.Lock()
	inputHz := s.inputHz
	s.stateMu.Unlock()

	samples := resampleLinear(pcm16ToFloat32(raw), inputHz, omniInputRate)
	s.bufMu.Lock()
	s.pcmBuf = append(s.pcmBuf, samples...)
	s.bufMu.Unlock()
	s.flushUnits(ctx, false, false, 0)
}

func (s *realtimeSession) handleAudioCommit(ctx context.Context) {
	if err := s.ensureBackend(ctx); err != nil {
		_ = s.sendError(ctx, err.Error())
		return
	}
	s.stateMu.Lock()
	iid := s.itemID
	s.stateMu.Unlock()
	_ = s.sendClient(ctx, map[string]any{
		"type":    "input_audio_buffer.committed",
		"item_id": iid,
	})
	// Flush buffered speech and allow trailing silence continuation units so a
	// multi-second full-duplex voice reply can finish cleanly after commit.
	s.flushUnits(ctx, true, false, 12)
}

func (s *realtimeSession) handleResponseCreate(ctx context.Context) bool {
	if err := s.ensureBackend(ctx); err != nil {
		_ = s.sendError(ctx, err.Error())
		return false
	}
	s.stateMu.Lock()
	rid := s.respID
	emitCreated := !s.responseActive
	s.responseActive = true
	s.cancelDraining = false
	s.stateMu.Unlock()
	if emitCreated {
		_ = s.sendClient(ctx, map[string]any{
			"type":     "response.created",
			"response": map[string]any{"id": rid, "status": "in_progress"},
		})
	}
	// Flush any buffered audio; if the buffer is empty and no tail pump is active,
	// send one immediate 1s silence cue so the duplex loop advances.
	s.stateMu.Lock()
	alreadyPumping := s.tailPumping
	s.stateMu.Unlock()
	s.flushUnits(ctx, true, !alreadyPumping, 4)
	return true
}

func (s *realtimeSession) handleResponseCancel(ctx context.Context) {
	s.bufMu.Lock()
	s.pcmBuf = nil
	s.bufMu.Unlock()

	s.backendMu.Lock()
	hasBackend := s.backend != nil
	s.backendMu.Unlock()

	s.stateMu.Lock()
	rid := s.respID
	s.tailUnitsLeft = 0
	s.listenPending = false
	s.speaking = false
	s.audioSeen = false
	s.responseActive = false
	if hasBackend {
		s.cancelDraining = true
	}
	if s.finishTimer != nil {
		s.finishTimer.Stop()
		s.finishTimer = nil
	}
	s.respID = newID("resp")
	s.itemID = newID("item")
	s.stateMu.Unlock()

	_ = s.sendClient(ctx, map[string]any{
		"type":        "response.cancelled",
		"response_id": rid,
	})

	// Immediately notify llama-omni-server with a force_listen silence unit so
	// the cancelled utterance stops promptly without poisoning the next user turn.
	if hasBackend {
		_ = s.sendUnit(ctx, make([]float32, omniUnitSamples), "", true)
	}
}
