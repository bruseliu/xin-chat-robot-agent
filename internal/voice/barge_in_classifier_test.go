package voice

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"xin-chat-robot-agent/internal/bargein"
	"xin-chat-robot-agent/internal/tts"
	"xin-chat-robot-agent/internal/vad"
)

type stubBargeInClassifier struct {
	mu       sync.Mutex
	decision func(aiText, userText string) bargein.Decision
	calls    []string
}

func (s *stubBargeInClassifier) Classify(_ context.Context, aiText, userText string) (bargein.Decision, error) {
	s.mu.Lock()
	s.calls = append(s.calls, userText)
	fn := s.decision
	s.mu.Unlock()
	return fn(aiText, userText), nil
}

func (s *stubBargeInClassifier) Close() error { return nil }

func TestSemanticBargeInSuppressesBackchannelAndVADStart(t *testing.T) {
	runner := newCancellableRunner()
	pipeline := NewPipeline(runner, nil, slog.Default())
	asr := newSegmentEndASR()
	speech := newCancellableTTS()
	processor := &fakeVoiceVAD{out: vad.AudioOutput{Chunk: vad.Chunk{Samples: []float32{0.1}, SampleRate: 16000}, VADStart: true}}
	clf := &stubBargeInClassifier{
		decision: func(_, userText string) bargein.Decision {
			return bargein.Decision{Label: bargein.LabelBackchannel, Confidence: 0.99}
		},
	}

	session, err := NewVoiceSession(pipeline, processor, asr, VoiceSessionConfig{
		UserID: "alice",
		BargeIn: BargeInConfig{
			Enabled:            true,
			Classifier:         clf,
			InterruptThreshold: 0.75,
		},
		TTSFactory: func(context.Context) (tts.Stream, error) {
			return speech, nil
		},
	})
	if err != nil {
		t.Fatalf("NewVoiceSession: %v", err)
	}
	defer session.Close()

	asr.sentences <- Transcript{Text: "讲一下原理", IsFinal: true}
	runner.awaitStart(t)
	// Simulate that TTS has already started speaking a chunk so activeAIText is populated.
	session.appendActiveAIText("原理是这样的，当电流通过线圈时会产生磁场。")

	// VADStart should NOT interrupt when semantic classifier is configured.
	if _, err := session.ProcessAudio(context.Background(), AudioChunk{Samples: []float32{0.1}, SampleRate: 16000}); err != nil {
		t.Fatalf("ProcessAudio: %v", err)
	}
	// Backchannel sentence should be suppressed without cancelling the active turn.
	asr.sentences <- Transcript{Text: "继续", IsFinal: true}

	time.Sleep(50 * time.Millisecond)
	if speech.cancelled.Load() {
		t.Fatalf("expected TTS to keep playing on VADStart + BACKCHANNEL")
	}
	calls, cancels := runner.counts()
	if calls != 1 || cancels != 0 {
		t.Fatalf("runner calls/cancels = %d/%d, want 1/0", calls, cancels)
	}
}

func TestSemanticBargeInInterruptsOnPartial(t *testing.T) {
	runner := newCancellableRunner()
	pipeline := NewPipeline(runner, nil, slog.Default())
	asr := newSegmentEndASR()
	speech := newCancellableTTS()
	processor := &fakeVoiceVAD{}
	clf := &stubBargeInClassifier{
		decision: func(_, userText string) bargein.Decision {
			if userText == "等等别订" {
				return bargein.Decision{Label: bargein.LabelInterrupt, Confidence: 0.98}
			}
			return bargein.Decision{Label: bargein.LabelBackchannel, Confidence: 0.95}
		},
	}

	session, err := NewVoiceSession(pipeline, processor, asr, VoiceSessionConfig{
		UserID: "alice",
		BargeIn: BargeInConfig{
			Enabled:            true,
			Classifier:         clf,
			InterruptThreshold: 0.75,
			MinPartialRunes:    2,
		},
		TTSFactory: func(context.Context) (tts.Stream, error) {
			return speech, nil
		},
	})
	if err != nil {
		t.Fatalf("NewVoiceSession: %v", err)
	}
	defer session.Close()

	asr.sentences <- Transcript{Text: "帮我订明天机票", IsFinal: true}
	runner.awaitStart(t)
	session.appendActiveAIText("我帮你查到了明天的航班，上午九点有一班国航。")

	// Backchannel partial should not interrupt.
	asr.partials <- Transcript{Text: "嗯嗯", IsPartial: true}
	time.Sleep(30 * time.Millisecond)
	if speech.cancelled.Load() {
		t.Fatalf("backchannel partial should not cancel TTS")
	}

	// Interrupt partial should immediately cancel TTS and emit interrupt marker.
	asr.partials <- Transcript{Text: "等等别订", IsPartial: true}
	types := collectTypes(t, session.Outputs(), func(types []string) bool {
		return contains(types, "interrupt")
	})
	if !contains(types, "interrupt") {
		t.Fatalf("expected interrupt marker on INTERRUPT partial, got types = %v", types)
	}
	if !speech.cancelled.Load() || !speech.closed.Load() {
		t.Fatalf("TTS not interrupted: cancelled=%v closed=%v", speech.cancelled.Load(), speech.closed.Load())
	}
}
