package protocol

import (
	"encoding/hex"
	"fmt"
	"path/filepath"
	"time"
)

const ClientSetupFeature = "runtime.client-setup.v1"

type PreparationSetup struct {
	InitialLanguage             string `json:"initial_language,omitempty"`
	ClientName                  string `json:"client_name"`
	CapabilityFile              string `json:"capability_file"`
	ManagementCapabilityFile    string `json:"management_capability_file"`
	RPCCapabilityFile           string `json:"rpc_capability_file,omitempty"`
	RPCManagementCapabilityFile string `json:"rpc_management_capability_file,omitempty"`
	SkillPack                   string `json:"skill_pack,omitempty"`
}

type SetupOutcome struct {
	Status      string     `json:"status"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	ActiveWork  int        `json:"active_work,omitempty"`
	Initialized bool       `json:"initialized,omitempty"`
	Replaced    bool       `json:"replaced,omitempty"`
}

const (
	SetupCreated   = "created"
	SetupRenewed   = "renewed"
	SetupUnchanged = "unchanged"
	SetupWaiting   = "waiting"
)

func ParseSetupReceipt(data []byte, directory string) (PreparationReceipt, error) {
	receipt, err := ParsePreparationReceipt(data, directory)
	if err != nil {
		return receipt, err
	}
	s := receipt.Setup
	if s == nil {
		return receipt, fmt.Errorf("%w: the preparation receipt has no setup outcome", ErrProtocol)
	}
	switch s.Status {
	case SetupCreated, SetupRenewed, SetupUnchanged:
		exe := receipt.Runtime.Executable
		digest, err := hex.DecodeString(receipt.Runtime.ExecutableSHA256)
		if s.ExpiresAt == nil || err != nil || len(digest) != 32 || !filepath.IsAbs(exe) || filepath.Clean(exe) != exe {
			return receipt, fmt.Errorf("%w: the setup outcome lacks its expiry or the serving build", ErrProtocol)
		}
	case SetupWaiting:
		if s.ActiveWork < 1 {
			return receipt, fmt.Errorf("%w: a waiting setup names no running work", ErrProtocol)
		}
	default:
		return receipt, fmt.Errorf("%w: unknown setup status", ErrProtocol)
	}
	return receipt, nil
}
