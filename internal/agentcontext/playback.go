package agentcontext

import (
	"context"
	"strings"
)

// PlaybackInterruption describes where the assistant's previous spoken reply
// was cut off so the next LLM turn can resume seamlessly if the user asks to
// continue.
type PlaybackInterruption struct {
	SpokenText   string
	UnspokenText string
}

type playbackInterruptionKey struct{}

// WithPlaybackInterruption attaches an ephemeral interrupted-playback snapshot
// to ctx. It is only injected into the model's system instruction for this turn
// and is never persisted to conversation history or long-term memory.
func WithPlaybackInterruption(ctx context.Context, info PlaybackInterruption) context.Context {
	if strings.TrimSpace(info.SpokenText) == "" && strings.TrimSpace(info.UnspokenText) == "" {
		return ctx
	}
	return context.WithValue(ctx, playbackInterruptionKey{}, info)
}

func PlaybackInterruptionFromContext(ctx context.Context) (PlaybackInterruption, bool) {
	if ctx == nil {
		return PlaybackInterruption{}, false
	}
	info, ok := ctx.Value(playbackInterruptionKey{}).(PlaybackInterruption)
	if !ok {
		return PlaybackInterruption{}, false
	}
	if strings.TrimSpace(info.SpokenText) == "" && strings.TrimSpace(info.UnspokenText) == "" {
		return PlaybackInterruption{}, false
	}
	return info, true
}

func formatPlaybackInterruption(info PlaybackInterruption) string {
	spoken := trimRunesTail(strings.TrimSpace(info.SpokenText), 120)
	unspoken := trimRunesHead(strings.TrimSpace(info.UnspokenText), 240)
	if spoken == "" && unspoken == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("[最近一次语音播报中断位置]\n")
	b.WriteString("注意：你在最近一次长回复的语音播报中途被用户打断，虽然对话历史中记录了完整文本，但用户实际并没有听完：\n")
	if spoken != "" {
		b.WriteString("- 用户实际已听到（末尾）：")
		b.WriteString(spoken)
		b.WriteString("\n")
	}
	if unspoken != "" {
		b.WriteString("- 尚未播出的剩余内容：")
		b.WriteString(unspoken)
		b.WriteString("\n")
	}
	b.WriteString("如果用户问“刚刚说到/背到哪了”，请以“用户实际已听到”的末尾为准回答；如果用户要求继续、接着说或往下讲，请直接紧接着“已听到”的末尾继续输出尚未播出的内容，不要从头重复；如果用户切换了话题，则正常回答新问题。")
	return b.String()
}

func trimRunesTail(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return "…" + string(r[len(r)-maxRunes:])
}

func trimRunesHead(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}
