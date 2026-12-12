package authflow

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/bivlabs/biv/core/internal/provider"
)

func authorizationReason(code string) string {
	switch code {
	case "access_denied":
		return "authorization_denied"
	case "invalid_request", "unauthorized_client", "unsupported_response_type", "invalid_scope", "server_error", "temporarily_unavailable":
		return "authorization_error:" + code
	default:
		return "authorization_error"
	}
}

func legacyReason(reason string) bool {
	code, ok := strings.CutPrefix(reason, "authorization_error:")
	if !ok || len(code) == 0 || len(code) > 40 || code == "access_denied" {
		return false
	}
	for _, c := range code {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

func validID(id string) bool {
	b, err := hex.DecodeString(id)
	return err == nil && len(b) == 32 && hex.EncodeToString(b) == id
}

func validTransition(from, to State) bool {
	switch from {
	case "":
		return to == Queued
	case Queued:
		return to == AwaitingAuthorization || to == Failed || to == Interrupted
	case AwaitingAuthorization:
		return to == Exchanging || to == Failed || to == Cancelled || to == Expired || to == Interrupted
	case Exchanging:
		return to == Completed || to == Failed || to == Cancelled || to == Expired || to == Interrupted
	case Interrupted:
		return to == Completed
	}
	return false
}

func validData(data diskData) bool {
	if data.Version != 1 || data.Records == nil || len(data.Records) > maxRecords {
		return false
	}
	identities := make(map[string]bool)
	active := make(map[provider.Name]bool)
	for id, r := range data.Records {
		if !validID(id) || r.Info.LoginID != id || !validIdentity(r.ClientID) ||
			r.ClientID != r.Request.ClientID || !validIdentity(r.Request.RequestID) ||
			(r.Request.Provider != provider.OpenAI && r.Request.Provider != provider.Anthropic) ||
			r.Info.Provider != r.Request.Provider || r.Info.ExpiresAt.IsZero() ||
			len(r.Events) < 1 || len(r.Events) > 5 || r.Info.Sequence != uint64(len(r.Events)) {
			return false
		}
		key := r.ClientID + "/" + r.Request.RequestID
		if identities[key] {
			return false
		}
		identities[key] = true
		if !r.Info.State.Terminal() {
			if active[r.Info.Provider] {
				return false
			}
			active[r.Info.Provider] = true
		}
		var previous State
		for i, event := range r.Events {
			info := event.Info
			if event.Sequence != uint64(i+1) || info.Sequence != event.Sequence ||
				info.LoginID != id || info.Provider != r.Info.Provider || info.ExpiresAt != r.Info.ExpiresAt ||
				info.AuthorizationURL != "" || !validTransition(previous, info.State) {
				return false
			}
			switch info.State {
			case Queued, AwaitingAuthorization, Exchanging:
				if info.SanitizedError != "" || info.Result != nil {
					return false
				}
			case Completed:
				if info.SanitizedError != "" || info.Result == nil || !matchesReceipt(r, *info.Result) {
					return false
				}
			case Failed:
				switch info.SanitizedError {
				case "unsupported_provider_flow", "callback_unavailable", "authorization_denied", "authorization_error", "exchange_failed", "revision_conflict", "auth_in_use":
				default:
					if !legacyReason(info.SanitizedError) {
						return false
					}
				}
				if info.Result != nil {
					return false
				}
			case Cancelled:
				if info.SanitizedError != "cancelled" || info.Result != nil {
					return false
				}
			case Expired:
				if info.SanitizedError != "expired" || info.Result != nil {
					return false
				}
			case Interrupted:
				if (info.SanitizedError != "unconfirmed" && info.SanitizedError != "recovery_required") || info.Result != nil {
					return false
				}
			default:
				return false
			}
			previous = info.State
		}
		final, _ := json.Marshal(r.Events[len(r.Events)-1].Info)
		current, _ := json.Marshal(r.Info)
		if !bytes.Equal(final, current) {
			return false
		}
	}
	return true
}
