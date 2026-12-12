package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) ReviewGoalRecovery(ctx context.Context, id string, request protocol.GoalRecoveryRequest) (protocol.GoalRecoveryReview, error) {
	if err := protocol.ValidateID(id); err != nil {
		return protocol.GoalRecoveryReview{}, err
	}
	if err := request.Validate(); err != nil {
		return protocol.GoalRecoveryReview{}, err
	}
	body, err := json.Marshal(request)
	if err != nil {
		return protocol.GoalRecoveryReview{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/goals/"+id+"/recovery-review", body)
	if err != nil {
		return protocol.GoalRecoveryReview{}, err
	}
	var review protocol.GoalRecoveryReview
	if err := json.Unmarshal(data, &review); err != nil {
		return protocol.GoalRecoveryReview{}, err
	}
	if review.GoalID != id || review.ReviewID != request.RequestID ||
		review.ControlRevision != request.ExpectedControl || review.UncertainRun != request.UncertainRun {
		return protocol.GoalRecoveryReview{}, fmt.Errorf("%w: recovery review differs from its request", protocol.ErrProtocol)
	}
	return review, nil
}
