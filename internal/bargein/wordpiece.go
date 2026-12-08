package bargein

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"unicode"
)

const (
	defaultMaxLen        = 96
	maxInputCharsPerWord = 100
	tokenCLS             = "[CLS]"
	tokenSEP             = "[SEP]"
	tokenUNK             = "[UNK]"
)

// WordPieceTokenizer implements BERT Chinese WordPiece tokenization compatible
// with Hugging Face BertTokenizer (do_lower_case=True, CJK character splitting,
// punctuation splitting, and greedy longest-match subword splitting).
type WordPieceTokenizer struct {
	vocab map[string]int64
	clsID int64
	sepID int64
	unkID int64
}

// LoadWordPieceTokenizer loads a standard BERT vocab.txt (one token per line).
func LoadWordPieceTokenizer(vocabPath string) (*WordPieceTokenizer, error) {
	f, err := os.Open(vocabPath)
	if err != nil {
		return nil, fmt.Errorf("open vocab %q: %w", vocabPath, err)
	}
	defer f.Close()

	vocab := make(map[string]int64, 24000)
	scanner := bufio.NewScanner(f)
	var id int64
	for scanner.Scan() {
		tok := strings.TrimRight(scanner.Text(), "\r\n")
		vocab[tok] = id
		id++
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read vocab %q: %w", vocabPath, err)
	}
	clsID, ok := vocab[tokenCLS]
	if !ok {
		return nil, fmt.Errorf("vocab %q missing %s", vocabPath, tokenCLS)
	}
	sepID, ok := vocab[tokenSEP]
	if !ok {
		return nil, fmt.Errorf("vocab %q missing %s", vocabPath, tokenSEP)
	}
	unkID, ok := vocab[tokenUNK]
	if !ok {
		return nil, fmt.Errorf("vocab %q missing %s", vocabPath, tokenUNK)
	}
	return &WordPieceTokenizer{
		vocab: vocab,
		clsID: clsID,
		sepID: sepID,
		unkID: unkID,
	}, nil
}

// EncodePair encodes (aiText, userText) as [CLS] ai [SEP] user [SEP] with
// token_type_ids (0 for AI, 1 for user) and truncation="only_first" so the
// user's utterance is preserved whenever possible.
func (t *WordPieceTokenizer) EncodePair(aiText, userText string, maxLen int) (inputIDs, attentionMask, tokenTypeIDs []int64) {
	if maxLen <= 3 {
		maxLen = defaultMaxLen
	}
	aiIDs := t.encodeText(aiText)
	userIDs := t.encodeText(userText)

	// Budget excluding [CLS], [SEP], [SEP].
	budget := maxLen - 3
	if len(aiIDs)+len(userIDs) > budget {
		// Mirror Hugging Face truncation="only_first": trim first sequence first.
		maxAI := budget - len(userIDs)
		if maxAI < 0 {
			maxAI = 0
		}
		if len(aiIDs) > maxAI {
			aiIDs = aiIDs[:maxAI]
		}
		if len(userIDs) > budget {
			userIDs = userIDs[:budget]
		}
	}

	seqLen := 3 + len(aiIDs) + len(userIDs)
	inputIDs = make([]int64, 0, seqLen)
	attentionMask = make([]int64, seqLen)
	tokenTypeIDs = make([]int64, 0, seqLen)

	inputIDs = append(inputIDs, t.clsID)
	tokenTypeIDs = append(tokenTypeIDs, 0)

	inputIDs = append(inputIDs, aiIDs...)
	for range aiIDs {
		tokenTypeIDs = append(tokenTypeIDs, 0)
	}

	inputIDs = append(inputIDs, t.sepID)
	tokenTypeIDs = append(tokenTypeIDs, 0)

	inputIDs = append(inputIDs, userIDs...)
	for range userIDs {
		tokenTypeIDs = append(tokenTypeIDs, 1)
	}

	inputIDs = append(inputIDs, t.sepID)
	tokenTypeIDs = append(tokenTypeIDs, 1)

	for i := range attentionMask {
		attentionMask[i] = 1
	}
	return inputIDs, attentionMask, tokenTypeIDs
}

func (t *WordPieceTokenizer) encodeText(text string) []int64 {
	basicTokens := basicTokenize(text)
	ids := make([]int64, 0, len(basicTokens))
	for _, tok := range basicTokens {
		ids = append(ids, t.wordPiece(tok)...)
	}
	return ids
}

func (t *WordPieceTokenizer) wordPiece(token string) []int64 {
	runes := []rune(token)
	if len(runes) == 0 {
		return nil
	}
	if len(runes) > maxInputCharsPerWord {
		return []int64{t.unkID}
	}
	if id, ok := t.vocab[token]; ok {
		return []int64{id}
	}

	var out []int64
	start := 0
	for start < len(runes) {
		end := len(runes)
		var matchedID int64
		matched := false
		for start < end {
			substr := string(runes[start:end])
			if start > 0 {
				substr = "##" + substr
			}
			if id, ok := t.vocab[substr]; ok {
				matchedID = id
				matched = true
				break
			}
			end--
		}
		if !matched {
			return []int64{t.unkID}
		}
		out = append(out, matchedID)
		start = end
	}
	return out
}

func basicTokenize(text string) []string {
	var cleaned strings.Builder
	cleaned.Grow(len(text) * 2)
	for _, r := range text {
		if r == 0 || r == 0xfffd || isControl(r) {
			continue
		}
		if isWhitespace(r) {
			cleaned.WriteByte(' ')
			continue
		}
		if isChineseChar(r) {
			cleaned.WriteByte(' ')
			cleaned.WriteRune(r)
			cleaned.WriteByte(' ')
			continue
		}
		cleaned.WriteRune(unicode.ToLower(r))
	}

	fields := strings.Fields(cleaned.String())
	var out []string
	for _, tok := range fields {
		out = append(out, splitOnPunctuation(tok)...)
	}
	return out
}

func splitOnPunctuation(token string) []string {
	var out []string
	var cur strings.Builder
	for _, r := range token {
		if isPunctuation(r) {
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
			out = append(out, string(r))
		} else {
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func isWhitespace(r rune) bool {
	if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
		return true
	}
	return unicode.Is(unicode.Zs, r)
}

func isControl(r rune) bool {
	if r == '\t' || r == '\n' || r == '\r' {
		return false
	}
	return unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r)
}

func isPunctuation(r rune) bool {
	if (r >= 33 && r <= 47) || (r >= 58 && r <= 64) ||
		(r >= 91 && r <= 96) || (r >= 123 && r <= 126) {
		return true
	}
	return unicode.IsPunct(r)
}

func isChineseChar(r rune) bool {
	return (r >= 0x4E00 && r <= 0x9FFF) ||
		(r >= 0x3400 && r <= 0x4DBF) ||
		(r >= 0x20000 && r <= 0x2A6DF) ||
		(r >= 0x2A700 && r <= 0x2B73F) ||
		(r >= 0x2B740 && r <= 0x2B81F) ||
		(r >= 0x2B820 && r <= 0x2CEAF) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0x2F800 && r <= 0x2FA1F)
}
