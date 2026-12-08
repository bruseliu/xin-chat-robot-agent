package bargein

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestWordPieceEncodePair(t *testing.T) {
	vocabPath := "../../models/bargein/vocab.txt"
	if _, err := os.Stat(vocabPath); err != nil {
		t.Skip("exported vocab.txt not present on host")
	}
	tok, err := LoadWordPieceTokenizer(vocabPath)
	if err != nil {
		t.Fatalf("LoadWordPieceTokenizer: %v", err)
	}

	ids, mask, types := tok.EncodePair("原理是这样的", "继续", 96)
	// [CLS] 原 理 是 这 样 的 [SEP] 继 续 [SEP] -> 11 tokens
	if len(ids) != 11 || len(mask) != 11 || len(types) != 11 {
		t.Fatalf("unexpected lengths: ids=%d mask=%d types=%d", len(ids), len(mask), len(types))
	}
	if ids[0] != tok.clsID || ids[7] != tok.sepID || ids[10] != tok.sepID {
		t.Fatalf("unexpected special tokens: %v", ids)
	}
	for i := 0; i <= 7; i++ {
		if types[i] != 0 {
			t.Fatalf("types[%d]=%d, want 0", i, types[i])
		}
	}
	for i := 8; i <= 10; i++ {
		if types[i] != 1 {
			t.Fatalf("types[%d]=%d, want 1", i, types[i])
		}
	}
}

func TestONNXClassifierRealModel(t *testing.T) {
	modelPath := "../../models/bargein/bargein_int8.onnx"
	vocabPath := "../../models/bargein/vocab.txt"
	if _, err := os.Stat(modelPath); err != nil {
		t.Skip("exported bargein_int8.onnx not present on host")
	}

	clf, err := NewONNXClassifier(ONNXConfig{
		ModelPath:    modelPath,
		VocabPath:    vocabPath,
		MaxLen:       96,
		IntraThreads: 4,
	})
	if err != nil {
		t.Fatalf("NewONNXClassifier: %v", err)
	}
	defer clf.Close()

	cases := []struct {
		ai   string
		user string
		want Label
	}{
		{"明天北京天气晴，最高气温二十五度，适合户外活动。", "嗯", LabelBackchannel},
		{"原理是这样的", "继续", LabelBackchannel},
		{"我来从1数到100,1,2,3,4,5", "接着数", LabelBackchannel},
		{"我来从1数到100,1,2,3,4,5", "不用数了", LabelInterrupt},
		{"我帮你查到了明天的航班，上午九点有一班国航。", "等等别订", LabelInterrupt},
		{"明天北京天气晴，最高气温二十五度，适合户外活动。", "最高气温二", LabelIgnore},
	}

	for _, tc := range cases {
		start := time.Now()
		dec, err := clf.Classify(context.Background(), tc.ai, tc.user)
		dur := time.Since(start)
		if err != nil {
			t.Fatalf("Classify(%q, %q): %v", tc.ai, tc.user, err)
		}
		t.Logf("[%s %.1f%%] (%v) [USER]%s | IGNORE=%.1f%% BACKCHANNEL=%.1f%% INTERRUPT=%.1f%%",
			dec.Label, dec.Confidence*100, dur, tc.user,
			dec.Scores[0]*100, dec.Scores[1]*100, dec.Scores[2]*100)
		if dec.Label != tc.want {
			t.Errorf("Classify(%q, %q) = %s (%.1f%%), want %s", tc.ai, tc.user, dec.Label, dec.Confidence*100, tc.want)
		}
	}
}
