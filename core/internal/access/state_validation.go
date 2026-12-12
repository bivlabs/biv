package access

import "encoding/hex"

func validID(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 32 && hex.EncodeToString(decoded) == value
}

func validControlData(data controlFile) bool {
	return data.Version == 1 && validID(data.Key) && validMetadata(data.controlData)
}

func validMetadata(data controlData) bool {
	if len(data.Routes) != 4 || data.Requests == nil || len(data.Requests) > maxRequests {
		return false
	}
	for key, state := range data.Routes {
		s := state.Snapshot
		if !validRoute(s.Provider, s.Mode) || key != routeKey(s.Provider, s.Mode) ||
			s.ActiveUses != 0 || (s.Configured && (!validID(s.BindingID) || s.Revision == 0)) ||
			(!s.Configured && s.BindingID != "") ||
			(s.ExpiresAt != nil && s.ExpiresAt.IsZero()) ||
			(s.LastVerifiedAt != nil && s.LastVerifiedAt.IsZero()) {
			return false
		}
		switch s.AuthState {
		case NotConfigured:
			if s.Configured || s.ExpiresAt != nil || s.LastVerifiedAt != nil {
				return false
			}
		case Unverified, ReauthRequired:
			if !s.Configured {
				return false
			}
		case RefreshVerified:
			if !s.Configured || s.LastVerifiedAt == nil {
				return false
			}
		case RecoveryRequired:
		default:
			return false
		}
	}
	for id, record := range data.Requests {
		if !validRequestID(id) || !validID(record.Fingerprint) {
			return false
		}
		state, ok := data.Routes[record.Route]
		if !ok {
			return false
		}
		if record.Receipt == nil {
			if !state.Pending {
				return false
			}
			continue
		}
		r := record.Receipt
		if r.RequestID != id || r.ProviderRevocation != "not_performed" ||
			(r.Operation != Set && r.Operation != Delete) ||
			routeKey(r.Snapshot.Provider, r.Snapshot.Mode) != record.Route ||
			r.Snapshot.Revision == 0 || r.Snapshot.Revision > state.Snapshot.Revision ||
			r.Snapshot.ActiveUses != 0 ||
			(r.Operation == Set && (!r.Snapshot.Configured || !validID(r.Snapshot.BindingID) || r.Snapshot.AuthState != Unverified)) ||
			(r.Operation == Delete && (r.Snapshot.Configured || r.Snapshot.BindingID != "" || r.Snapshot.AuthState != NotConfigured)) {
			return false
		}
	}
	return true
}
