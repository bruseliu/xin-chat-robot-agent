package voice

import (
	"math"
	"strings"
	"sync"
	"time"

	"xin-chat-robot-agent/internal/agentcontext"
)

// playbackTracker tracks the assistant's current spoken utterance across the
// gap between server-side TTS synthesis finishing and client-side audio
// playout finishing. It also maps playback duration back to the spoken/unspoken
// split point in the generated text when interrupted.
type playbackTracker struct {
	mu             sync.Mutex
	sampleRate     int
	fullText       string
	totalAudioMs   int64
	startedAt      time.Time
	endAt          time.Time
	clientPlayedMs int64
	hasClientPos   bool
	completed      bool

	pending          *agentcontext.PlaybackInterruption
	pendingTurnsLeft int
}

const interruptedContextTTLTurns = 3

func (p *playbackTracker) start(sampleRate int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if sampleRate <= 0 {
		sampleRate = 16000
	}
	p.sampleRate = sampleRate
	p.fullText = ""
	p.totalAudioMs = 0
	p.startedAt = time.Time{}
	p.endAt = time.Time{}
	p.clientPlayedMs = 0
	p.hasClientPos = false
	p.completed = false
}

func (p *playbackTracker) appendText(chunk string) {
	chunk = strings.TrimSpace(chunk)
	if chunk == "" {
		return
	}
	p.mu.Lock()
	p.fullText += chunk
	p.mu.Unlock()
}

func (p *playbackTracker) recordPCM(pcmBytes int, now time.Time) {
	if pcmBytes <= 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	sr := p.sampleRate
	if sr <= 0 {
		sr = 16000
	}
	// 16-bit mono PCM: 2 bytes per sample.
	chunkMs := int64(pcmBytes) * 1000 / int64(sr*2)
	if chunkMs <= 0 {
		chunkMs = 1
	}
	if p.startedAt.IsZero() {
		p.startedAt = now
		p.endAt = now.Add(time.Duration(chunkMs) * time.Millisecond)
	} else {
		base := p.endAt
		if now.After(base) {
			base = now
		}
		p.endAt = base.Add(time.Duration(chunkMs) * time.Millisecond)
	}
	p.totalAudioMs += chunkMs
}

// reportClientProgress updates the exact playback position reported by the
// client. When done is true, the client has drained its playback buffer.
func (p *playbackTracker) reportClientProgress(playedMs int64, done bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if playedMs >= 0 {
		p.clientPlayedMs = playedMs
		p.hasClientPos = true
	}
	if done {
		p.completed = true
		p.endAt = time.Time{}
	}
}

// isPlaying reports whether client-side audio playback is still estimated to be
// in progress (even if server-side LLM/TTS synthesis already finished).
func (p *playbackTracker) isPlaying(now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.completed || p.endAt.IsZero() {
		return false
	}
	return now.Before(p.endAt)
}

// activeAITextWindow returns the trailing text around what the user is hearing
// right now (up to maxRunes) for the semantic barge-in classifier.
func (p *playbackTracker) activeAITextWindow(now time.Time, maxRunes int) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fullText == "" {
		return ""
	}
	spoken, _ := p.splitAtLocked(now)
	target := spoken
	if target == "" {
		target = p.fullText
	}
	runes := []rune(target)
	if len(runes) > maxRunes {
		return string(runes[len(runes)-maxRunes:])
	}
	return target
}

// markInterrupted captures the spoken/unspoken split at now, stores it as
// pending context for the next LLM turn, and clears active playback state.
func (p *playbackTracker) markInterrupted(now time.Time) (agentcontext.PlaybackInterruption, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	var info agentcontext.PlaybackInterruption
	hasInfo := false
	if p.fullText != "" && !p.completed {
		spoken, unspoken := p.splitAtLocked(now)
		if strings.TrimSpace(unspoken) != "" {
			info = agentcontext.PlaybackInterruption{
				SpokenText:   spoken,
				UnspokenText: unspoken,
			}
			copied := info
			p.pending = &copied
			p.pendingTurnsLeft = interruptedContextTTLTurns
			hasInfo = true
		}
	}
	p.completed = true
	p.endAt = time.Time{}
	return info, hasInfo
}

// consumePending returns the recent interruption snapshot for up to
// interruptedContextTTLTurns subsequent turns so a flow like
// "暂时先别背了" -> "刚刚背到哪了" -> "接着背" retains the breakpoint.
func (p *playbackTracker) consumePending() (agentcontext.PlaybackInterruption, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pending == nil || p.pendingTurnsLeft <= 0 {
		p.pending = nil
		p.pendingTurnsLeft = 0
		return agentcontext.PlaybackInterruption{}, false
	}
	info := *p.pending
	p.pendingTurnsLeft--
	if p.pendingTurnsLeft <= 0 {
		p.pending = nil
	}
	return info, true
}

func (p *playbackTracker) splitAtLocked(now time.Time) (spoken, unspoken string) {
	runes := []rune(p.fullText)
	if len(runes) == 0 {
		return "", ""
	}
	if p.totalAudioMs <= 0 || p.startedAt.IsZero() {
		// Text was generated but no PCM has played yet.
		return "", p.fullText
	}
	var playedMs int64
	if p.hasClientPos {
		playedMs = p.clientPlayedMs
	} else {
		playedMs = now.Sub(p.startedAt).Milliseconds()
	}
	if playedMs < 0 {
		playedMs = 0
	}
	if playedMs >= p.totalAudioMs {
		return p.fullText, ""
	}
	ratio := float64(playedMs) / float64(p.totalAudioMs)
	cut := int(math.Round(float64(len(runes)) * ratio))
	if cut < 0 {
		cut = 0
	}
	if cut > len(runes) {
		cut = len(runes)
	}
	return string(runes[:cut]), string(runes[cut:])
}
