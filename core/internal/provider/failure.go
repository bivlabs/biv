package provider

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

var ErrContextOverflow = errors.New("model context window exceeded")

var ErrModelUnavailable = fmt.Errorf("%w", ErrInvalidInput)

func NamesModel(text string) bool {
	return strings.Contains(strings.ToLower(text), "model")
}

const ClaudeCodeTooOld = "claude_code_version_too_old"

var ErrRouteProcess = errors.New("route process failed")

const (
	PhaseBeforeFirstByte = "before_first_byte"
	PhaseMidStream       = "mid_stream"
	PhaseToolWait        = "tool_wait"
	PhaseProcessStart    = "process_start"
)

var Reasons = []string{
	"rate_limit_short", "plan_window_used", "spend_cap", "overloaded", "rate_limit_unknown",
	"auth_expired", "auth_revoked", "model_entitlement",
	"context_overflow", "provider_state_rejected", "image_rejected", "policy_refusal", "bad_request",
	"stream_cut", "stream_stall", "server_error", "route_process_failed", "unknown",
}

type Detail struct {
	Err   error
	Phase string
	Code  string
	Body  []byte
}

func (d *Detail) Error() string { return d.Err.Error() }
func (d *Detail) Unwrap() error { return d.Err }

type Failure struct {
	Category      string
	Retryable     bool
	Refreshable   bool
	Status        int
	Delay         time.Duration
	HasDelay      bool
	Code          string
	ResetAt       time.Time
	StateRejected bool
	Reason        string
	ProviderCode  string
	RequestID     string
	Phase         string
	Body          []byte
}

var fixedCodes = []string{
	"rate_limit_exceeded", "slow_down", "server_is_overloaded",
	"insufficient_quota", "billing_hard_limit_reached", "enforced_spend_limit_reached",
	"billing_error", "overloaded_error", "api_error",
	"usage_limit_reached", "usage_not_included",
	"invalid_encrypted_content", "thinking_signature_invalid", "thinking_block_rejected",
	"invalid_prompt", "unsupported_content_type", "context_length_exceeded",
	ClaudeCodeTooOld,
}

var documentedCodes = []string{
	"invalid_request_error", "authentication_error", "permission_error", "not_found_error",
	"request_too_large", "rate_limit_error", "timeout_error",
	"invalid_api_key", "model_not_found", "server_error", "content_policy_violation", "content_filter",
	"invalid_image", "invalid_image_format", "invalid_image_url", "image_too_large", "image_parse_error",
	"compaction_signature_invalid", "compaction_content_mismatch", "compaction_block_misplaced",
	"compaction_nothing_to_summarize", "compaction_unavailable", "prefix_binding_mismatch", "model_binding_mismatch",
	"error_max_turns", "error_during_execution", "error_max_budget_usd", "error",
}

var (
	imageCodes  = []string{"invalid_image", "invalid_image_format", "invalid_image_url", "image_too_large", "image_parse_error"}
	policyCodes = []string{"content_policy_violation", "content_filter"}
	modelCodes  = []string{"model_not_found", "not_found_error"}
)

func ProviderCode(code string) string {
	if code == "" || slices.Contains(fixedCodes, code) || slices.Contains(documentedCodes, code) {
		return code
	}
	sum := sha256.Sum256([]byte(code))
	return fmt.Sprintf("sha256:%x:%d", sum[:6], len(code))
}

func requestID(header http.Header) string {
	for _, name := range []string{"Request-Id", "X-Request-Id"} {
		if value := CleanRequestID(header.Get(name)); value != "" {
			return value
		}
	}
	return ""
}

func CleanRequestID(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 128 || strings.IndexFunc(value, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_.:", r))
	}) >= 0 {
		return ""
	}
	return value
}

func HTTPFailure(response *http.Response, code string) *HTTPError {
	failure := &HTTPError{Status: response.StatusCode, ProviderCode: ProviderCode(code), RequestID: requestID(response.Header)}
	if slices.Contains(fixedCodes, code) {
		failure.Code = code
	}
	raw := strings.TrimSpace(response.Header.Get("Retry-After"))
	if seconds, err := strconv.ParseUint(raw, 10, 64); err == nil {
		failure.HasRetryAfter = true
		failure.RetryAfter = time.Duration(math.MaxInt64)
		if seconds <= uint64(math.MaxInt64/int64(time.Second)) {
			failure.RetryAfter = time.Duration(seconds) * time.Second
		}
	} else if date, err := http.ParseTime(raw); err == nil {
		failure.HasRetryAfter = true
		failure.RetryAfter = max(0, time.Until(date))
	}
	return failure
}

func Classify(err error) Failure {
	failure := classify(err)
	var detail *Detail
	if errors.As(err, &detail) {
		failure.Phase, failure.ProviderCode, failure.Body = detail.Phase, ProviderCode(detail.Code), detail.Body
	}
	var response *HTTPError
	if errors.As(err, &response) {
		failure.ProviderCode, failure.RequestID = response.ProviderCode, response.RequestID
		if len(response.Body) > 0 {
			failure.Body = response.Body
		}
	}
	failure.Reason = reason(err, failure, response)
	return failure
}

func classify(err error) Failure {
	switch {
	case errors.Is(err, context.Canceled):
		return Failure{Category: "cancelled"}
	case errors.Is(err, context.DeadlineExceeded):
		return Failure{Category: "deadline"}
	case errors.Is(err, ErrIncompleteStream):
		return Failure{Category: "incomplete_stream", Retryable: true}
	case errors.Is(err, ErrOutputLimit):
		return Failure{Category: "output_limit"}
	case errors.Is(err, ErrContextOverflow):
		return Failure{Category: "context_overflow", Code: "context_length_exceeded"}
	case errors.Is(err, ErrInvalidInput):
		return Failure{Category: "invalid_input"}
	}
	var response *HTTPError
	if !errors.As(err, &response) {
		if errors.Is(err, ErrAuthentication) || errors.Is(err, ErrCredentials) {
			return Failure{Category: "authentication"}
		}
		return Failure{Category: "unknown"}
	}
	failure := Failure{Category: "unknown", Status: response.Status,
		Delay: response.RetryAfter, HasDelay: response.HasRetryAfter,
		Code: response.Code, ResetAt: response.ResetAt}
	failure.StateRejected = response.Status == 400 && slices.Contains(
		[]string{"invalid_encrypted_content", "thinking_signature_invalid", "thinking_block_rejected"}, response.Code)
	switch response.Code {
	case "insufficient_quota", "billing_hard_limit_reached", "enforced_spend_limit_reached", "billing_error":
		failure.Category = "budget"
		return failure
	case "context_length_exceeded":
		failure.Category = "context_overflow"
		return failure
	}
	switch response.Status {
	case 401:
		failure.Category, failure.Refreshable = "authentication", true
	case 402:
		failure.Category = "budget"
	case 403:
		failure.Category = "permission"
	case 400, 404, 409, 413, 422:
		failure.Category = "invalid_input"
	case 429:
		failure.Category = "rate_limit"
		failure.Retryable = response.HasRetryAfter || response.Code == "rate_limit_exceeded" || response.Code == "slow_down"
	case 500:
		failure.Category, failure.Retryable = "unavailable", response.Code == "api_error"
	case 503:
		failure.Category = "unavailable"
		failure.Retryable = response.Code == "server_is_overloaded" || response.HasRetryAfter
	case 529:
		failure.Category, failure.Retryable = "unavailable", true
	}
	return failure
}

func reason(err error, failure Failure, response *HTTPError) string {
	switch {
	case failure.Category == "cancelled" || failure.Category == "deadline":
		return ""
	case errors.Is(err, ErrStreamIdle):
		return "stream_stall"
	case errors.Is(err, ErrIncompleteStream):
		return "stream_cut"
	case failure.Category == "context_overflow":
		return "context_overflow"
	case errors.Is(err, ErrRouteProcess):
		return "route_process_failed"
	}
	if response == nil {
		switch {
		case errors.Is(err, ErrModelUnavailable):
			return "model_entitlement"
		case errors.Is(err, ErrInvalidInput), errors.Is(err, ErrOutputLimit):
			return "bad_request"
		case errors.Is(err, ErrAuthentication), errors.Is(err, ErrCredentials):
			return "auth_revoked"
		}
		return "unknown"
	}
	code, named, status := response.Code, response.ProviderCode, response.Status
	switch {
	case failure.Category == "budget":
		return "spend_cap"
	case code == "usage_limit_reached":
		return "plan_window_used"
	case code == "usage_not_included", code == ClaudeCodeTooOld:
		return "model_entitlement"
	case failure.StateRejected:
		return "provider_state_rejected"
	case code == "unsupported_content_type" || slices.Contains(imageCodes, named):
		return "image_rejected"
	case code == "invalid_prompt" || slices.Contains(policyCodes, named):
		return "policy_refusal"
	case status == 529 || code == "overloaded_error" || code == "server_is_overloaded":
		return "overloaded"
	case status == 429 && (code == "rate_limit_exceeded" || code == "slow_down" ||
		response.HasRetryAfter && response.RetryAfter <= time.Minute):
		return "rate_limit_short"
	case status == 429:
		return "rate_limit_unknown"
	case status == 401:
		return "auth_expired"
	case status == 403, (status == 400 || status == 404) && slices.Contains(modelCodes, named),
		status == 404 && response.ModelNamed:
		return "model_entitlement"
	case status == 400, status == 404, status == 409, status == 413, status == 422:
		return "bad_request"
	case status >= 500:
		return "server_error"
	}
	return "unknown"
}
