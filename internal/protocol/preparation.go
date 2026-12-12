package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
)

const PreparationFeature = "runtime.prepare.v1"
const ClientFeature = "runtime.clients.v1"

type PreparationRequest struct {
	Version          int               `json:"version"`
	RequiredFeatures []string          `json:"required_features"`
	Setup            *PreparationSetup `json:"setup,omitempty"`
}

type RuntimeInfo struct {
	Product          string   `json:"product"`
	Version          int      `json:"version"`
	InstanceID       string   `json:"instance_id"`
	PID              int      `json:"pid"`
	Socket           string   `json:"socket"`
	Directory        string   `json:"data_dir"`
	GoVersion        string   `json:"go_version"`
	Features         []string `json:"features"`
	Executable       string   `json:"executable,omitempty"`
	ExecutableSHA256 string   `json:"executable_sha256,omitempty"`
}

type PreparationReceipt struct {
	Version int           `json:"version"`
	Started bool          `json:"started"`
	Runtime RuntimeInfo   `json:"runtime"`
	Setup   *SetupOutcome `json:"setup,omitempty"`
}

func ParsePreparationReceipt(data []byte, directory string) (PreparationReceipt, error) {
	var receipt PreparationReceipt
	if len(data) > 64<<10 {
		return receipt, fmt.Errorf("%w: preparation receipt exceeds 64 KiB", ErrProtocol)
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	if err := decoder.Decode(&receipt); err != nil {
		return receipt, fmt.Errorf("%w: invalid preparation receipt", ErrProtocol)
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return receipt, fmt.Errorf("%w: trailing preparation receipt", ErrProtocol)
	}
	info := receipt.Runtime
	if receipt.Version != 1 || info.Product != "biv-core" || info.Version != 1 ||
		info.InstanceID == "" || len(info.InstanceID) > 128 || info.PID <= 0 ||
		info.Directory != directory || info.Socket != filepath.Join(directory, "core.sock") ||
		!slices.Contains(info.Features, PreparationFeature) || !slices.Contains(info.Features, ClientFeature) {
		return receipt, fmt.Errorf("%w: preparation receipt does not identify the selected instance", ErrProtocol)
	}
	return receipt, nil
}
