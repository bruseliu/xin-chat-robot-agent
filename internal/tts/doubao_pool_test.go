package tts

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestDoubaoPoolReusesConnectionAcrossTurns(t *testing.T) {
	var dialCount atomic.Int32
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dialCount.Add(1)
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		defer conn.Close()
		// Handle multiple sequential sessions on the same WebSocket connection.
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			start, err := parseServerFrame(raw)
			if err != nil || start.Event != eventStartSession {
				t.Errorf("expected start session, got %+v err=%v", start, err)
				return
			}
			writeServerFrame(t, conn, messageFullServer, eventSessionStart, start.SessionID, []byte(`{}`))
			task := readClientFrame(t, conn)
			if task.Event != eventTaskRequest {
				t.Errorf("task event = %d", task.Event)
				return
			}
			finish := readClientFrame(t, conn)
			if finish.Event != eventFinishSession {
				t.Errorf("finish event = %d", finish.Event)
				return
			}
			writeServerFrame(t, conn, messageAudio, eventTTSResponse, start.SessionID, []byte{9, 8, 7})
			writeServerFrame(t, conn, messageFullServer, eventSessionDone, start.SessionID, []byte(`{}`))
		}
	}))
	defer server.Close()

	url := "ws" + strings.TrimPrefix(server.URL, "http")
	pool, err := NewDoubaoPool(DoubaoConfig{
		URL:         url,
		AppID:       "app",
		AccessToken: "token",
		ResourceID:  "resource",
		Speaker:     "voice",
		SampleRate:  16000,
		Timeout:     2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewDoubaoPool: %v", err)
	}
	defer pool.Close()

	for turn := 1; turn <= 3; turn++ {
		s, err := pool.NewStream(context.Background())
		if err != nil {
			t.Fatalf("turn %d NewStream: %v", turn, err)
		}
		if err := s.WriteText(context.Background(), "你好"); err != nil {
			t.Fatalf("turn %d WriteText: %v", turn, err)
		}
		if err := s.Finish(context.Background()); err != nil {
			t.Fatalf("turn %d Finish: %v", turn, err)
		}
		chunk := <-s.Audio()
		if len(chunk.PCM) != 3 {
			t.Fatalf("turn %d unexpected pcm len %d", turn, len(chunk.PCM))
		}
		finalChunk := <-s.Audio()
		if !finalChunk.Final {
			t.Fatalf("turn %d expected final chunk", turn)
		}
		if err := s.Close(); err != nil {
			t.Fatalf("turn %d Close: %v", turn, err)
		}
	}

	if got := dialCount.Load(); got != 1 {
		t.Fatalf("expected 1 WebSocket dial reused across 3 turns, got %d", got)
	}
}

func TestDoubaoPoolDiscardsCancelledConnection(t *testing.T) {
	var dialCount atomic.Int32
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dialCount.Add(1)
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		start, _ := parseServerFrame(raw)
		writeServerFrame(t, conn, messageFullServer, eventSessionStart, start.SessionID, []byte(`{}`))
		// Wait until client cancels/closes.
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer server.Close()

	url := "ws" + strings.TrimPrefix(server.URL, "http")
	pool, err := NewDoubaoPool(DoubaoConfig{
		URL:         url,
		AppID:       "app",
		AccessToken: "token",
		ResourceID:  "resource",
		Speaker:     "voice",
		SampleRate:  16000,
		Timeout:     2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewDoubaoPool: %v", err)
	}
	defer pool.Close()

	s1, err := pool.NewStream(context.Background())
	if err != nil {
		t.Fatalf("s1: %v", err)
	}
	_ = s1.Cancel(context.Background())
	_ = s1.Close()

	s2, err := pool.NewStream(context.Background())
	if err != nil {
		t.Fatalf("s2: %v", err)
	}
	_ = s2.Close()

	if got := dialCount.Load(); got != 2 {
		t.Fatalf("expected cancelled conn to be discarded (2 dials), got %d", got)
	}
}
