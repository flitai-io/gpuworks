package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type realtimeSession struct {
	bridge *omniBridge
	client *websocket.Conn

	sendMu      sync.Mutex
	backendMu   sync.Mutex
	backend     *websocket.Conn
	backendDone chan struct{}

	sid          string
	model        string
	inputHz      int
	instructions string
	useTTS       bool

	bufMu       sync.Mutex
	pcmBuf      []float32
	latestFrame string
	forceListen bool
	unitSeq     int

	stateMu        sync.Mutex
	speaking       bool
	listenPending  bool
	audioSeen      bool
	finishTimer    *time.Timer
	respID         string
	itemID         string
	responseActive bool
	tailUnitsLeft  int
	unitCh         chan struct{}
}

func (b *omniBridge) handleRealtime(w http.ResponseWriter, r *http.Request) {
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
	defer conn.CloseNow()

	// llama-omni-server serves one active omni session at a time.
	if !b.sessionSem.TryLock() {
		_ = conn.Close(websocket.StatusTryAgainLater, "another omni session is active")
		return
	}
	defer b.sessionSem.Unlock()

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
			if err := s.ensureBackend(ctx); err != nil {
				_ = s.sendError(ctx, err.Error())
				return
			}
			s.stateMu.Lock()
			rid := s.respID
			s.stateMu.Unlock()
			_ = s.sendClient(ctx, map[string]any{
				"type":     "response.created",
				"response": map[string]any{"id": rid, "status": "in_progress"},
			})
			// Flush any buffered audio or a 1s silence cue so the duplex loop advances.
			s.flushUnits(ctx, true, 4)
		case "response.cancel":
			s.bufMu.Lock()
			s.forceListen = true
			s.bufMu.Unlock()
			s.stateMu.Lock()
			rid := s.respID
			s.tailUnitsLeft = 0
			s.listenPending = false
			s.speaking = false
			s.audioSeen = false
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
		}
	}
}

func (s *realtimeSession) handleSessionUpdate(ctx context.Context, ev map[string]any) {
	sess, _ := ev["session"].(map[string]any)
	if sess != nil {
		if sr, ok := asInt(sess["input_sample_rate"]); ok && sr >= 8000 && sr <= 48000 {
			s.inputHz = sr
		}
		if inst, ok := sess["instructions"].(string); ok && strings.TrimSpace(inst) != "" {
			s.instructions = inst
		}
		if mods, ok := sess["modalities"].([]any); ok && len(mods) > 0 {
			hasAudio := false
			for _, m := range mods {
				if str, _ := m.(string); str == "audio" {
					hasAudio = true
				}
			}
			s.useTTS = hasAudio
		}
	}
	if err := s.ensureBackend(ctx); err != nil {
		_ = s.sendError(ctx, err.Error())
		return
	}
	ack := map[string]any{
		"type": "session.updated",
		"session": map[string]any{
			"id":                  s.sid,
			"model":               s.model,
			"modalities":          []string{"audio", "text"},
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
	samples := resampleLinear(pcm16ToFloat32(raw), s.inputHz, omniInputRate)
	s.bufMu.Lock()
	s.pcmBuf = append(s.pcmBuf, samples...)
	s.bufMu.Unlock()
	s.flushUnits(ctx, false, 0)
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
	s.flushUnits(ctx, true, 12)
}

func (s *realtimeSession) ensureBackend(ctx context.Context) error {
	s.backendMu.Lock()
	defer s.backendMu.Unlock()
	if s.backend != nil {
		return nil
	}
	dialCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	bc, _, err := websocket.Dial(dialCtx, s.bridge.backendWSURL(), nil)
	if err != nil {
		return fmt.Errorf("connect omni backend: %w", err)
	}
	bc.SetReadLimit(64 * 1024 * 1024)

	payload := map[string]any{
		"mode":    "full_duplex",
		"use_tts": s.useTTS,
	}
	if s.instructions != "" {
		payload["instructions"] = s.instructions
	}
	if err := wsjson.Write(dialCtx, bc, map[string]any{
		"type":    "session.init",
		"payload": payload,
	}); err != nil {
		bc.CloseNow()
		return fmt.Errorf("send session.init: %w", err)
	}
	var created map[string]any
	if err := wsjson.Read(dialCtx, bc, &created); err != nil {
		bc.CloseNow()
		return fmt.Errorf("read session.created: %w", err)
	}
	if created["type"] != "session.created" {
		bc.CloseNow()
		return fmt.Errorf("unexpected backend init reply: %v", created["type"])
	}
	s.backend = bc
	s.backendDone = make(chan struct{})
	go s.pumpBackend(ctx, bc)
	return nil
}

func (s *realtimeSession) closeBackend() {
	s.backendMu.Lock()
	bc := s.backend
	done := s.backendDone
	s.backend = nil
	s.backendMu.Unlock()
	s.stateMu.Lock()
	if s.finishTimer != nil {
		s.finishTimer.Stop()
		s.finishTimer = nil
	}
	s.stateMu.Unlock()
	if bc != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = wsjson.Write(closeCtx, bc, map[string]any{"type": "session.close"})
		cancel()
		_ = bc.Close(websocket.StatusNormalClosure, "done")
		if done != nil {
			select {
			case <-done:
			case <-time.After(3 * time.Second):
			}
		}
	}
}

func (s *realtimeSession) flushUnits(ctx context.Context, padFinal bool, tailUnits int) {
	for {
		var unit []float32
		var frame string
		var forceListen bool
		s.bufMu.Lock()
		if len(s.pcmBuf) >= omniUnitSamples {
			unit = make([]float32, omniUnitSamples)
			copy(unit, s.pcmBuf[:omniUnitSamples])
			s.pcmBuf = s.pcmBuf[omniUnitSamples:]
			frame = s.latestFrame
			s.latestFrame = ""
			forceListen = s.forceListen
			s.forceListen = false
		} else if padFinal && len(s.pcmBuf) > 0 {
			unit = make([]float32, omniUnitSamples)
			copy(unit, s.pcmBuf)
			s.pcmBuf = nil
			frame = s.latestFrame
			s.latestFrame = ""
			forceListen = s.forceListen
			s.forceListen = false
		}
		s.bufMu.Unlock()
		if unit == nil {
			break
		}
		if err := s.sendUnit(ctx, unit, frame, forceListen); err != nil {
			return
		}
	}
	if tailUnits > 0 {
		s.stateMu.Lock()
		s.tailUnitsLeft = max(s.tailUnitsLeft, tailUnits)
		s.stateMu.Unlock()
		go s.pumpTailSilence(ctx)
	}
}

func (s *realtimeSession) pumpTailSilence(ctx context.Context) {
	silence := make([]float32, omniUnitSamples)
	for {
		s.stateMu.Lock()
		left := s.tailUnitsLeft
		if left <= 0 {
			s.stateMu.Unlock()
			return
		}
		s.tailUnitsLeft--
		s.stateMu.Unlock()

		// Wait briefly for previous unit's backend response before sending next silence unit.
		select {
		case <-ctx.Done():
			return
		case <-s.unitCh:
			select {
			case <-ctx.Done():
				return
			case <-time.After(150 * time.Millisecond):
			}
		case <-time.After(1200 * time.Millisecond):
		}

		// Stop tail pumping if the client started pushing fresh audio or cancelled.
		s.bufMu.Lock()
		hasFresh := len(s.pcmBuf) > 0
		s.bufMu.Unlock()
		if hasFresh {
			s.stateMu.Lock()
			s.tailUnitsLeft = 0
			s.stateMu.Unlock()
			return
		}
		if err := s.sendUnit(ctx, silence, "", false); err != nil {
			return
		}
	}
}

func (s *realtimeSession) sendUnit(ctx context.Context, samples []float32, frameB64 string, forceListen bool) error {
	s.backendMu.Lock()
	bc := s.backend
	s.backendMu.Unlock()
	if bc == nil {
		return fmt.Errorf("backend not connected")
	}
	s.bufMu.Lock()
	seq := s.unitSeq
	s.unitSeq++
	s.bufMu.Unlock()

	input := map[string]any{
		"input_id":    fmt.Sprintf("unit-%d", seq),
		"sample_rate": omniInputRate,
		"audio": map[string]any{
			"source": "base64",
			"format": "pcm_f32le",
			"data":   float32ToBase64(samples),
		},
	}
	if frameB64 != "" {
		input["video_frames"] = []string{frameB64}
	}
	if forceListen {
		input["force_listen"] = true
	}
	return wsjson.Write(ctx, bc, map[string]any{
		"type":  "input.append",
		"input": input,
	})
}

func (s *realtimeSession) pumpBackend(ctx context.Context, bc *websocket.Conn) {
	defer close(s.backendDone)
	for {
		var ev map[string]any
		if err := wsjson.Read(ctx, bc, &ev); err != nil {
			return
		}
		evType, _ := ev["type"].(string)
		switch evType {
		case "response.output.delta":
			kind, _ := ev["kind"].(string)
			switch kind {
			case "text":
				txt, _ := ev["text"].(string)
				if txt != "" {
					rid, iid := s.markSpeaking(ctx, false)
					_ = s.sendClient(ctx, map[string]any{
						"type":        "response.audio_transcript.delta",
						"response_id": rid,
						"item_id":     iid,
						"delta":       txt,
					})
				}
			case "audio":
				b64, _ := ev["audio"].(string)
				if f32, err := base64ToFloat32(b64); err == nil && len(f32) > 0 {
					rid, iid := s.markSpeaking(ctx, true)
					pcm16 := float32ToPCM16(f32)
					_ = s.sendClient(ctx, map[string]any{
						"type":        "response.audio.delta",
						"response_id": rid,
						"item_id":     iid,
						"delta":       base64.StdEncoding.EncodeToString(pcm16),
					})
					s.stateMu.Lock()
					if s.listenPending {
						s.scheduleFinalizeLocked(ctx, 350*time.Millisecond)
					}
					s.stateMu.Unlock()
				}
			case "listen":
				s.stateMu.Lock()
				wasSpeaking := s.speaking
				if wasSpeaking {
					s.tailUnitsLeft = 0
					if !s.useTTS {
						s.finalizeLocked(ctx)
					} else {
						s.listenPending = true
						wait := 1200 * time.Millisecond
						if s.audioSeen {
							wait = 350 * time.Millisecond
						}
						s.scheduleFinalizeLocked(ctx, wait)
					}
				}
				s.stateMu.Unlock()
				s.signalUnitDone()
			}
		case "response.done":
			// A full-duplex speak unit completed; keep response open across multi-unit
			// utterances until a listen unit or end-of-turn arrives, unless the turn ended.
			s.signalUnitDone()
		case "session.closed":
			s.stateMu.Lock()
			if s.speaking {
				s.finalizeLocked(ctx)
			}
			s.stateMu.Unlock()
			return
		}
	}
}

func (s *realtimeSession) scheduleFinalizeLocked(ctx context.Context, d time.Duration) {
	if s.finishTimer != nil {
		s.finishTimer.Stop()
	}
	s.finishTimer = time.AfterFunc(d, func() {
		s.stateMu.Lock()
		if !s.speaking || !s.listenPending {
			s.stateMu.Unlock()
			return
		}
		rid, iid := s.clearSpeakingLocked()
		s.stateMu.Unlock()
		s.emitResponseDone(ctx, rid, iid)
	})
}

func (s *realtimeSession) finalizeLocked(ctx context.Context) {
	rid, iid := s.clearSpeakingLocked()
	s.stateMu.Unlock()
	s.emitResponseDone(ctx, rid, iid)
	s.stateMu.Lock()
}

func (s *realtimeSession) clearSpeakingLocked() (string, string) {
	rid := s.respID
	iid := s.itemID
	s.speaking = false
	s.listenPending = false
	s.audioSeen = false
	s.tailUnitsLeft = 0
	if s.finishTimer != nil {
		s.finishTimer.Stop()
		s.finishTimer = nil
	}
	s.respID = newID("resp")
	s.itemID = newID("item")
	return rid, iid
}

func (s *realtimeSession) emitResponseDone(ctx context.Context, rid, iid string) {
	_ = s.sendClient(ctx, map[string]any{
		"type":        "response.audio.done",
		"response_id": rid,
		"item_id":     iid,
	})
	_ = s.sendClient(ctx, map[string]any{
		"type":     "response.done",
		"response": map[string]any{"id": rid, "status": "completed"},
	})
}

func (s *realtimeSession) markSpeaking(ctx context.Context, isAudio bool) (string, string) {
	s.stateMu.Lock()
	first := !s.speaking
	s.speaking = true
	if isAudio {
		s.audioSeen = true
	} else if s.listenPending {
		// Model resumed speaking text before the audio drain timer fired.
		s.listenPending = false
		if s.finishTimer != nil {
			s.finishTimer.Stop()
			s.finishTimer = nil
		}
	}
	rid := s.respID
	iid := s.itemID
	s.stateMu.Unlock()
	if first {
		_ = s.sendClient(ctx, map[string]any{"type": "input_audio_buffer.speech_started"})
	}
	return rid, iid
}

func (s *realtimeSession) signalUnitDone() {
	select {
	case s.unitCh <- struct{}{}:
	default:
	}
}

func (s *realtimeSession) sendClient(ctx context.Context, msg any) error {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	return wsjson.Write(ctx, s.client, msg)
}

func (s *realtimeSession) sendError(ctx context.Context, msg string) error {
	return s.sendClient(ctx, map[string]any{
		"type":  "error",
		"error": map[string]any{"message": msg},
	})
}
