package bargein

import "context"

// Label is the semantic barge-in decision for a user utterance arriving while
// the assistant is speaking.
type Label string

const (
	LabelIgnore      Label = "IGNORE"
	LabelBackchannel Label = "BACKCHANNEL"
	LabelInterrupt   Label = "INTERRUPT"
)

// Decision holds the predicted class and per-class softmax probabilities.
// Scores is ordered as [IGNORE, BACKCHANNEL, INTERRUPT].
type Decision struct {
	Label      Label
	Confidence float64
	Scores     [3]float64
}

// Classifier predicts whether userText spoken while the assistant is saying
// aiText should interrupt the active reply.
type Classifier interface {
	Classify(ctx context.Context, aiText, userText string) (Decision, error)
	Close() error
}
