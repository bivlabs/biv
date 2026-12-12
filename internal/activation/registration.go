package activation

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

type Registration struct {
	Version                     int        `json:"version"`
	Executable                  string     `json:"executable"`
	SHA256                      string     `json:"sha256"`
	Directory                   string     `json:"data_dir"`
	CapabilityFile              string     `json:"capability_file"`
	ManagementCapabilityFile    string     `json:"management_capability_file,omitempty"`
	RPCCapabilityFile           string     `json:"rpc_capability_file,omitempty"`
	RPCManagementCapabilityFile string     `json:"rpc_management_capability_file,omitempty"`
	ExpiresAt                   *time.Time `json:"expires_at,omitempty"`
	SkillPack                   string     `json:"skill_pack,omitempty"`
	BivCoreVersion              string     `json:"biv_core_version,omitempty"`
	BivSHA256                   string     `json:"biv_sha256,omitempty"`
}

func ReadRegistration(path string) (_ *Registration, err error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read execution service registration: %w", err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("inspect execution service registration: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > 16<<10 {
		return nil, fmt.Errorf("execution service registration must be a regular file within 16 KiB")
	}
	data, err := io.ReadAll(io.LimitReader(file, (16<<10)+1))
	if err != nil {
		return nil, fmt.Errorf("read execution service registration: %w", err)
	}
	if len(data) > 16<<10 {
		return nil, fmt.Errorf("execution service registration exceeds 16 KiB")
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	var registration Registration
	if err := decoder.Decode(&registration); err != nil {
		return nil, fmt.Errorf("invalid execution service registration")
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("trailing execution service registration")
	}
	digest, err := hex.DecodeString(registration.SHA256)
	if err != nil || len(digest) != 32 || registration.Version != 1 {
		return nil, fmt.Errorf("unsupported execution service registration or executable digest")
	}
	paths := []string{registration.Executable, registration.Directory, registration.CapabilityFile}
	for _, optional := range []string{registration.ManagementCapabilityFile, registration.RPCCapabilityFile,
		registration.RPCManagementCapabilityFile, registration.SkillPack} {
		if optional != "" {
			paths = append(paths, optional)
		}
	}
	if own, err := hex.DecodeString(registration.BivSHA256); err != nil || len(own) != 32 && registration.BivSHA256 != "" ||
		len(registration.BivCoreVersion) > 200 || strings.ContainsAny(registration.BivCoreVersion, "\r\n\x00") {
		return nil, fmt.Errorf("unsupported execution service registration or executable digest")
	}
	for _, path := range paths {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || !utf8.ValidString(path) ||
			strings.ContainsRune(path, 0) || len(path) > 4096 {
			return nil, fmt.Errorf("execution service registration requires exact absolute paths")
		}
	}
	return &registration, nil
}
