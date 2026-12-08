//go:build cgo

package bargein

// #cgo CFLAGS: -Wall -Werror -std=c99 -I${SRCDIR}/../../third_party/onnxruntime/linux-x64-1.18.1/include
// #cgo LDFLAGS: -L${SRCDIR}/../../third_party/onnxruntime/linux-x64-1.18.1/lib -Wl,-rpath,${SRCDIR}/../../third_party/onnxruntime/linux-x64-1.18.1/lib -lonnxruntime
// #include <stdlib.h>
// #include "ort_bargein.h"
import "C"

import (
	"context"
	"fmt"
	"math"
	"sync"
	"unsafe"
)

// ONNXConfig configures an in-process ONNX Runtime barge-in classifier.
type ONNXConfig struct {
	ModelPath    string
	VocabPath    string
	MaxLen       int
	IntraThreads int
}

// ONNXClassifier runs the fine-tuned MacBERT ONNX model in-process via cgo.
// A single instance is safe for concurrent use across VoiceSessions.
type ONNXClassifier struct {
	tokenizer *WordPieceTokenizer
	maxLen    int

	mu     sync.RWMutex
	handle *C.BargeInOrtHandle
}

var _ Classifier = (*ONNXClassifier)(nil)

var idToLabel = [3]Label{LabelIgnore, LabelBackchannel, LabelInterrupt}

func NewONNXClassifier(cfg ONNXConfig) (*ONNXClassifier, error) {
	if cfg.ModelPath == "" {
		return nil, fmt.Errorf("bargein ONNX model path is required")
	}
	if cfg.VocabPath == "" {
		return nil, fmt.Errorf("bargein vocab path is required")
	}
	if cfg.MaxLen <= 0 {
		cfg.MaxLen = defaultMaxLen
	}
	if cfg.IntraThreads <= 0 {
		cfg.IntraThreads = 4
	}

	tok, err := LoadWordPieceTokenizer(cfg.VocabPath)
	if err != nil {
		return nil, err
	}

	cPath := C.CString(cfg.ModelPath)
	defer C.free(unsafe.Pointer(cPath))

	var handle *C.BargeInOrtHandle
	var errBuf [512]C.char
	rc := C.bargein_ort_create(
		cPath,
		C.int(cfg.IntraThreads),
		&handle,
		&errBuf[0],
		C.size_t(len(errBuf)),
	)
	if rc != 0 {
		return nil, fmt.Errorf("create bargein ONNX session: %s", C.GoString(&errBuf[0]))
	}
	return &ONNXClassifier{
		tokenizer: tok,
		maxLen:    cfg.MaxLen,
		handle:    handle,
	}, nil
}

func (c *ONNXClassifier) Classify(ctx context.Context, aiText, userText string) (Decision, error) {
	if c == nil {
		return Decision{}, fmt.Errorf("nil ONNXClassifier")
	}
	if err := ctx.Err(); err != nil {
		return Decision{}, err
	}

	inputIDs, attentionMask, tokenTypeIDs := c.tokenizer.EncodePair(aiText, userText, c.maxLen)
	if len(inputIDs) == 0 {
		return Decision{}, fmt.Errorf("empty tokenized input")
	}

	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.handle == nil {
		return Decision{}, fmt.Errorf("bargein ONNX classifier is closed")
	}

	var logits [3]C.float
	var errBuf [512]C.char
	rc := C.bargein_ort_infer(
		c.handle,
		(*C.int64_t)(unsafe.Pointer(&inputIDs[0])),
		(*C.int64_t)(unsafe.Pointer(&attentionMask[0])),
		(*C.int64_t)(unsafe.Pointer(&tokenTypeIDs[0])),
		C.int64_t(len(inputIDs)),
		&logits[0],
		&errBuf[0],
		C.size_t(len(errBuf)),
	)
	if rc != 0 {
		return Decision{}, fmt.Errorf("bargein ONNX infer: %s", C.GoString(&errBuf[0]))
	}

	probs := softmax3(float64(logits[0]), float64(logits[1]), float64(logits[2]))
	best := 0
	for i := 1; i < 3; i++ {
		if probs[i] > probs[best] {
			best = i
		}
	}
	return Decision{
		Label:      idToLabel[best],
		Confidence: probs[best],
		Scores:     probs,
	}, nil
}

func (c *ONNXClassifier) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.handle != nil {
		C.bargein_ort_destroy(c.handle)
		c.handle = nil
	}
	return nil
}

func softmax3(a, b, c float64) [3]float64 {
	m := math.Max(a, math.Max(b, c))
	ea := math.Exp(a - m)
	eb := math.Exp(b - m)
	ec := math.Exp(c - m)
	sum := ea + eb + ec
	return [3]float64{ea / sum, eb / sum, ec / sum}
}
