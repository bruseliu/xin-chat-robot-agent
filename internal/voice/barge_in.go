package voice

import (
	"time"

	"xin-chat-robot-agent/internal/bargein"
)

const (
	defaultBargeInDrainTimeout       = 500 * time.Millisecond
	defaultBargeInInterruptThreshold = 0.75
	defaultBargeInMinPartialRunes    = 2
	defaultBargeInClassifyTimeout    = 100 * time.Millisecond
)

// BargeInConfig controls whether a new utterance may interrupt the turn that is
// already running.
//
// When disabled the session is half-duplex: a sentence arriving mid-turn is
// dropped and the current reply plays to completion. This is the echo-safe mode
// — with speakers and no acoustic echo cancellation the microphone picks up the
// assistant's own TTS, and an enabled barge-in would let the assistant interrupt
// itself. Enable it only when the input is echo-free (headphones, or AEC applied
// upstream).
type BargeInConfig struct {
	Enabled bool
	// DrainTimeout bounds how long an interrupt waits for the cancelled turn and
	// its TTS forwarder to unwind before giving up and relying on the output
	// epoch to discard whatever they still produce.
	DrainTimeout time.Duration
	// Classifier optionally gates barge-in semantically (IGNORE / BACKCHANNEL /
	// INTERRUPT). When non-nil, VADStart no longer blindly cancels TTS; instead
	// streaming partials and final sentences are classified against the active
	// assistant utterance.
	Classifier bargein.Classifier
	// InterruptThreshold is the minimum INTERRUPT probability required to trigger
	// an interrupt when Classifier is set. Defaults to 0.75.
	InterruptThreshold float64
	// MinPartialRunes is the minimum trimmed rune count before a partial
	// transcript is sent to Classifier. Defaults to 2.
	MinPartialRunes int
}

func (c BargeInConfig) normalize() BargeInConfig {
	if c.DrainTimeout <= 0 {
		c.DrainTimeout = defaultBargeInDrainTimeout
	}
	if c.InterruptThreshold <= 0 || c.InterruptThreshold > 1 {
		c.InterruptThreshold = defaultBargeInInterruptThreshold
	}
	if c.MinPartialRunes <= 0 {
		c.MinPartialRunes = defaultBargeInMinPartialRunes
	}
	return c
}
