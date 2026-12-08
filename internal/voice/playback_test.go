package voice

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"xin-chat-robot-agent/internal/agent"
	"xin-chat-robot-agent/internal/agentcontext"
	"xin-chat-robot-agent/internal/bargein"
	"xin-chat-robot-agent/internal/tts"
)

func TestPlaybackTrackerSplitsAtClientPosition(t *testing.T) {
	var p playbackTracker
	t0 := time.Now()
	p.start(16000)
	p.appendText("先帝创业未半而中道崩殂今天下三分益州疲弊")
	// 16kHz * 2 bytes/sample = 32000 bytes/sec -> 10 seconds of audio.
	p.recordPCM(320000, t0)
	if !p.isPlaying(t0.Add(2 * time.Second)) {
		t.Fatalf("expected playback to be active at +2s")
	}

	// Client reports it played 5000ms (50% of 10000ms).
	p.reportClientProgress(5000, false)
	info, ok := p.markInterrupted(t0.Add(5 * time.Second))
	if !ok {
		t.Fatalf("expected interruption snapshot")
	}
	if info.SpokenText != "先帝创业未半而中道崩" || info.UnspokenText != "殂今天下三分益州疲弊" {
		t.Fatalf("unexpected split: spoken=%q unspoken=%q", info.SpokenText, info.UnspokenText)
	}
	if p.isPlaying(t0.Add(5 * time.Second)) {
		t.Fatalf("expected playback inactive after markInterrupted")
	}

	// Pending interruption persists for interruptedContextTTLTurns turns, then expires.
	for i := 0; i < interruptedContextTTLTurns; i++ {
		got, ok := p.consumePending()
		if !ok || got.UnspokenText != info.UnspokenText {
			t.Fatalf("consumePending #%d = (%+v, %v)", i+1, got, ok)
		}
	}
	if _, ok := p.consumePending(); ok {
		t.Fatalf("expected consumePending after TTL to be empty")
	}
}

type playbackCapturingRunner struct {
	mu            sync.Mutex
	interruptions []agentcontext.PlaybackInterruption
	calls         int
}

func (r *playbackCapturingRunner) RunTurn(ctx context.Context, input agent.TurnInput) (agent.TurnOutput, error) {
	return r.RunTurnStream(ctx, input, nil)
}

func (r *playbackCapturingRunner) RunTurnStream(ctx context.Context, input agent.TurnInput, yield func(agent.StreamEvent) bool) (agent.TurnOutput, error) {
	r.mu.Lock()
	r.calls++
	if info, ok := agentcontext.PlaybackInterruptionFromContext(ctx); ok {
		r.interruptions = append(r.interruptions, info)
	}
	r.mu.Unlock()
	reply := "先帝创业未半而中道崩殂今天下三分益州疲弊"
	if yield != nil {
		yield(agent.StreamEvent{Type: agent.StreamEventLLMDelta, TextDelta: reply, Partial: true})
	}
	return agent.TurnOutput{Text: reply}, nil
}

type fastFinishTTS struct {
	pcm   []byte
	audio chan tts.AudioChunk
	errs  chan error
}

func newFastFinishTTS(pcm []byte) *fastFinishTTS {
	ch := make(chan tts.AudioChunk, 2)
	ch <- tts.AudioChunk{PCM: pcm}
	ch <- tts.AudioChunk{Final: true}
	close(ch)
	errs := make(chan error)
	close(errs)
	return &fastFinishTTS{pcm: pcm, audio: ch, errs: errs}
}

func (f *fastFinishTTS) WriteText(context.Context, string) error { return nil }
func (f *fastFinishTTS) Finish(context.Context) error            { return nil }
func (f *fastFinishTTS) Cancel(context.Context) error            { return nil }
func (f *fastFinishTTS) Audio() <-chan tts.AudioChunk            { return f.audio }
func (f *fastFinishTTS) Errors() <-chan error                    { return f.errs }
func (f *fastFinishTTS) SampleRate() int                         { return 16000 }
func (f *fastFinishTTS) Close() error                            { return nil }

func TestPostSynthesisPlaybackSuppressesBackchannelAndInjectsResumeContext(t *testing.T) {
	runner := &playbackCapturingRunner{}
	pipeline := NewPipeline(runner, nil, slog.Default())
	asr := newSegmentEndASR()
	clf := &stubBargeInClassifier{
		decision: func(_, userText string) bargein.Decision {
			if userText == "继续背" {
				return bargein.Decision{Label: bargein.LabelBackchannel, Confidence: 0.95}
			}
			return bargein.Decision{Label: bargein.LabelInterrupt, Confidence: 0.98}
		},
	}

	session, err := NewVoiceSession(pipeline, &fakeVoiceVAD{}, asr, VoiceSessionConfig{
		UserID: "alice",
		BargeIn: BargeInConfig{
			Enabled:            true,
			Classifier:         clf,
			InterruptThreshold: 0.75,
		},
		TTSFactory: func(context.Context) (tts.Stream, error) {
			// 10 seconds of 16kHz PCM emitted instantaneously so server-side turn
			// finishes right away while client playback is still running.
			return newFastFinishTTS(make([]byte, 320000)), nil
		},
	})
	if err != nil {
		t.Fatalf("NewVoiceSession: %v", err)
	}
	defer session.Close()

	// Turn 1: LLM + TTS synthesis finishes almost immediately, but 10s of audio is still playing.
	asr.sentences <- Transcript{Text: "背出师表", IsFinal: true}
	collectTypes(t, session.Outputs(), func(types []string) bool {
		return contains(types, "tts_end")
	})
	// Wait for turnActive to clear while playback is still active.
	deadline := time.Now().Add(time.Second)
	for session.turnActive.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !session.isAssistantSpeaking() {
		t.Fatalf("expected isAssistantSpeaking()=true while client audio is still playing")
	}

	// Client reports 4000ms played so far; user says "继续背" -> BACKCHANNEL must be suppressed!
	session.ReportPlaybackProgress(4000, false)
	asr.sentences <- Transcript{Text: "继续背", IsFinal: true}
	time.Sleep(40 * time.Millisecond)
	runner.mu.Lock()
	callsAfterBC := runner.calls
	runner.mu.Unlock()
	if callsAfterBC != 1 {
		t.Fatalf("backchannel during post-synthesis playback triggered new LLM turn: calls=%d, want 1", callsAfterBC)
	}

	// Now user truly interrupts ("停一下换个话题") -> must emit interrupt & inject spoken/unspoken into Turn 2!
	asr.sentences <- Transcript{Text: "停一下换个话题", IsFinal: true}
	collectTypes(t, session.Outputs(), func(types []string) bool {
		return contains(types, "interrupt")
	})
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		runner.mu.Lock()
		n := len(runner.interruptions)
		runner.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	runner.mu.Lock()
	defer runner.mu.Unlock()
	if len(runner.interruptions) != 1 {
		t.Fatalf("expected 1 playback interruption injected into turn 2, got %d", len(runner.interruptions))
	}
	got := runner.interruptions[0]
	if got.SpokenText == "" || got.UnspokenText == "" {
		t.Fatalf("expected non-empty spoken and unspoken text, got %+v", got)
	}
}
