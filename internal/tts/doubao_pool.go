package tts

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

type pooledDoubaoConn struct {
	conn   *websocket.Conn
	idleAt time.Time
}

// DoubaoPool reuses warm Doubao bidirectional TTS WebSocket connections across
// turns. A connection is only returned to the pool after a turn completes
// cleanly (SessionFinished received and not cancelled); interrupted or failed
// connections are discarded immediately.
type DoubaoPool struct {
	cfg     DoubaoConfig
	idleTTL time.Duration
	maxIdle int

	mu     sync.Mutex
	idle   []pooledDoubaoConn
	closed bool
}

func NewDoubaoPool(cfg DoubaoConfig) (*DoubaoPool, error) {
	cfg = normalizeDoubaoConfig(cfg)
	if strings.TrimSpace(cfg.AppID) == "" || strings.TrimSpace(cfg.AccessToken) == "" || strings.TrimSpace(cfg.Speaker) == "" {
		return nil, fmt.Errorf("doubao TTS app id, access token, and speaker are required")
	}
	return &DoubaoPool{
		cfg:     cfg,
		idleTTL: defaultDoubaoIdleTTL,
		maxIdle: 4,
	}, nil
}

// NewStream acquires a warm connection from the pool when available, falling
// back to dialing a fresh connection with fast timeouts and automatic retries.
func (p *DoubaoPool) NewStream(ctx context.Context) (*DoubaoStream, error) {
	if p == nil {
		return nil, fmt.Errorf("nil doubao TTS pool")
	}
	// 1. Try a warm idle connection first.
	for {
		conn := p.popIdle()
		if conn == nil {
			break
		}
		stream, err := startDoubaoSessionOnConn(ctx, conn, p.cfg, p.release)
		if err == nil {
			return stream, nil
		}
		// Warm connection expired or dropped on the server; discard and retry.
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}

	// 2. Dial a fresh connection with fast timeout + retries.
	var lastErr error
	attempts := p.cfg.MaxRetries + 1
	for attempt := 0; attempt < attempts; attempt++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		conn, err := dialDoubaoConn(ctx, p.cfg)
		if err != nil {
			lastErr = err
			continue
		}
		stream, err := startDoubaoSessionOnConn(ctx, conn, p.cfg, p.release)
		if err != nil {
			_ = conn.Close()
			lastErr = err
			continue
		}
		return stream, nil
	}
	return nil, lastErr
}

func (p *DoubaoPool) popIdle() *websocket.Conn {
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.idle) > 0 {
		last := p.idle[len(p.idle)-1]
		p.idle = p.idle[:len(p.idle)-1]
		if now.Sub(last.idleAt) > p.idleTTL {
			_ = last.conn.Close()
			continue
		}
		return last.conn
	}
	return nil
}

func (p *DoubaoPool) release(conn *websocket.Conn, reusable bool) {
	if conn == nil {
		return
	}
	if !reusable {
		_ = conn.Close()
		return
	}
	p.mu.Lock()
	if p.closed || len(p.idle) >= p.maxIdle {
		p.mu.Unlock()
		_ = conn.Close()
		return
	}
	p.idle = append(p.idle, pooledDoubaoConn{conn: conn, idleAt: time.Now()})
	p.mu.Unlock()
}

func (p *DoubaoPool) Close() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	conns := p.idle
	p.idle = nil
	p.mu.Unlock()

	for _, c := range conns {
		_ = c.conn.Close()
	}
	return nil
}
