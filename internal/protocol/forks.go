package protocol

import "fmt"

type ForkReference struct {
	RunID    string `json:"run_id"`
	Sequence uint64 `json:"sequence"`
}

func (f ForkReference) Validate() error {
	if ValidateID(f.RunID) != nil || f.Sequence == 0 {
		return fmt.Errorf("%w: fork requires a source run and positive committed sequence", ErrInvalid)
	}
	return nil
}

type ComparisonSide struct {
	Run     Run     `json:"run"`
	Through uint64  `json:"through"`
	Message *Event  `json:"message,omitempty"`
	Review  *Event  `json:"review,omitempty"`
	Usage   []Event `json:"usage"`
}

type Comparison struct {
	Left  ComparisonSide `json:"left"`
	Right ComparisonSide `json:"right"`
}
