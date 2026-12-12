package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/bivlabs/biv/core/internal/client"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/server/rpc"
)

type clientSetup struct {
	InitialLanguage             string `json:"initial_language,omitempty"`
	ClientName                  string `json:"client_name"`
	CapabilityFile              string `json:"capability_file"`
	ManagementCapabilityFile    string `json:"management_capability_file"`
	RPCCapabilityFile           string `json:"rpc_capability_file,omitempty"`
	RPCManagementCapabilityFile string `json:"rpc_management_capability_file,omitempty"`
	SkillPack                   string `json:"skill_pack,omitempty"`
}

const setupWaiting = "waiting"

type setupOutcome struct {
	Status      string     `json:"status"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	ActiveWork  int        `json:"active_work,omitempty"`
	Initialized bool       `json:"initialized,omitempty"`
	Replaced    bool       `json:"replaced,omitempty"`
}

func (s clientSetup) deliveryPaths() []string {
	paths := []string{s.CapabilityFile, s.ManagementCapabilityFile}
	if s.RPCCapabilityFile != "" {
		paths = append(paths, s.RPCCapabilityFile)
	}
	if s.RPCManagementCapabilityFile != "" {
		paths = append(paths, s.RPCManagementCapabilityFile)
	}
	return paths
}

func (s clientSetup) validate() error {
	if s.InitialLanguage != "" && s.InitialLanguage != "ko" && s.InitialLanguage != "en" {
		return fmt.Errorf("%w: language must be ko or en", errUsage)
	}
	paths := s.deliveryPaths()
	for i, path := range paths[2:] {
		if slices.Contains(paths[:2+i], path) {
			return fmt.Errorf("%w: RPC needs a separate capability file", errUsage)
		}
	}
	if s.SkillPack != "" {
		paths = append(paths, s.SkillPack)
	}
	for _, path := range paths {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || len(path) > 4096 {
			return fmt.Errorf("%w: setup paths must be absolute and clean", errUsage)
		}
	}
	if s.ClientName == "" || s.CapabilityFile == s.ManagementCapabilityFile {
		return fmt.Errorf("%w: setup needs a client name and two different capability files", errUsage)
	}
	return nil
}

func (c command) setupClient(ctx context.Context, request preparationRequest) (preparationResult, error) {
	setup := *request.Setup
	result := preparationResult{Version: 1, Setup: &setupOutcome{}}
	for _, path := range setup.deliveryPaths() {
		if err := checkDeliveryTarget(path); err != nil {
			return result, err
		}
	}
	rpcSocket := rpc.Socket(c.directory)
	for _, path := range setup.deliveryPaths()[2:] {
		if err := setup.checkRPCTarget(path, rpcSocket); err != nil {
			return result, err
		}
	}
	if err := server.Prepare(c.directory); err != nil {
		return result, err
	}
	authority := filepath.Join(c.directory, "control")
	if _, err := os.Lstat(authority); errors.Is(err, os.ErrNotExist) {
		if err := control.Initialize(authority); err != nil {
			return result, err
		}
		result.Setup.Initialized = true
	}
	token, err := control.ReadOperatorToken(authority)
	if err != nil {
		return result, fmt.Errorf("read this instance's administration key: %w", err)
	}
	c.client = client.NewWithToken(server.Socket(c.directory), token)
	executable, digest, err := server.CurrentExecutable()
	if err != nil {
		return result, fmt.Errorf("identify this executable: %w", err)
	}
	prepared, err := c.ensureRuntime(ctx, preparationRequest{Version: 1})
	if err != nil {
		return result, err
	}
	result.Started, result.Runtime = prepared.Started, prepared.Runtime
	if result.Runtime.Executable != executable || result.Runtime.ExecutableSHA256 != digest {
		active, err := c.activeWork(ctx)
		if err != nil {
			return result, err
		}
		if active > 0 {
			result.Setup.Status, result.Setup.ActiveWork = setupWaiting, active
			return result, nil
		}
		if err := c.replaceRuntime(ctx); err != nil {
			return result, err
		}
		if prepared, err = c.ensureRuntime(ctx, preparationRequest{Version: 1}); err != nil {
			return result, err
		}
		result.Started, result.Runtime, result.Setup.Replaced = prepared.Started, prepared.Runtime, true
	}
	for _, feature := range append(slices.Clone(request.RequiredFeatures), server.ClientSetupFeature) {
		if !slices.Contains(result.Runtime.Features, feature) {
			return result, fmt.Errorf("serving runtime lacks required feature %q", feature)
		}
	}
	var issued control.SetupResult
	if err := c.client.Call(ctx, http.MethodPost, "/v1/client-sessions/setup",
		map[string]string{"client_name": setup.ClientName}, &issued); err != nil {
		return result, fmt.Errorf("issue client capabilities: %w", err)
	}
	if err := core.RecordDeliveredTokens(c.directory, setup.deliveryPaths()...); err != nil {
		return result, fmt.Errorf("record the delivered capability files: %w", err)
	}
	socket := server.Socket(c.directory)
	if err := writeDelivery(setup.CapabilityFile, socket, issued.Task.Token); err != nil {
		return result, err
	}
	if err := writeDelivery(setup.ManagementCapabilityFile, socket, issued.Management.Token); err != nil {
		return result, err
	}
	for _, delivery := range []struct{ path, token string }{
		{setup.RPCCapabilityFile, issued.Task.Token},
		{setup.RPCManagementCapabilityFile, issued.Management.Token},
	} {
		if delivery.path == "" {
			continue
		}
		if err := setup.checkRPCTarget(delivery.path, rpcSocket); err != nil {
			return result, err
		}
		if err := writeDelivery(delivery.path, rpcSocket, delivery.token); err != nil {
			return result, err
		}
	}
	if setup.SkillPack != "" {
		if err := c.client.Call(ctx, http.MethodPost, "/v1/skills/packs",
			map[string]string{"action": "add", "path": setup.SkillPack}, nil); err != nil {
			return result, fmt.Errorf("register skill pack: %w", err)
		}
	}
	if setup.InitialLanguage != "" {
		if err := seedSetupLanguage(ctx, c.directory, setup.InitialLanguage); err != nil {
			return result, fmt.Errorf("seed setup language: %w", err)
		}
	}
	result.Setup.Status, result.Setup.ExpiresAt = issued.Status, &issued.ExpiresAt
	return result, nil
}

func (c command) activeWork(ctx context.Context) (int, error) {
	count := 0
	for _, path := range []string{"/v1/runs", "/v1/processes"} {
		var records []struct {
			State string `json:"state"`
		}
		if err := c.client.Call(ctx, http.MethodGet, path, nil, &records); err != nil {
			return 0, fmt.Errorf("count active work: %w", err)
		}
		for _, record := range records {
			if record.State == "running" {
				count++
			}
		}
	}
	return count, nil
}

func (c command) replaceRuntime(ctx context.Context) error {
	if err := c.client.Call(ctx, http.MethodPost, "/v1/shutdown", nil, nil); err != nil {
		return fmt.Errorf("stop the engine started from another executable: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		held, err := runtimeLockHeld(c.directory)
		if err != nil || !held {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the stopped engine did not release the instance: %w", ctx.Err())
		case <-tick.C:
		}
	}
}

func (s clientSetup) checkRPCTarget(path, socket string) error {
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		resolved, err := filepath.EvalSymlinks(dir)
		if err == nil {
			if resolved != dir {
				return fmt.Errorf("RPC capability folder is reached through a symlink")
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) || dir == filepath.Dir(dir) {
			return err
		}
	}
	if err := checkDeliveryTarget(path); err != nil {
		return err
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	for _, other := range s.deliveryPaths() {
		if other == path {
			continue
		}
		target, err := os.Lstat(other)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if os.SameFile(info, target) {
			return fmt.Errorf("RPC capability file aliases another delivery path")
		}
	}
	var prior struct {
		Socket string `json:"socket"`
	}
	if err := json.NewDecoder(io.LimitReader(file, 8192)).Decode(&prior); err != nil || prior.Socket != socket {
		return fmt.Errorf("RPC capability file must be new or bound to this RPC socket")
	}
	return nil
}

func checkDeliveryTarget(path string) error {
	directory := filepath.Dir(path)
	if resolved, err := filepath.EvalSymlinks(directory); err == nil && resolved != directory {
		return fmt.Errorf("capability file folder %s is reached through a symlink", directory)
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("capability file %s is a symlink or not a regular file", path)
	}
	return nil
}

func writeDelivery(path, socket, token string) (err error) {
	if err := checkDeliveryTarget(path); err != nil {
		return err
	}
	data, err := json.Marshal(struct {
		Version int    `json:"version"`
		Socket  string `json:"socket"`
		Token   string `json:"token"`
	}{1, socket, token})
	if err != nil {
		return err
	}
	data = append(data, '\n')
	defer clear(data)
	if current, err := os.ReadFile(path); err == nil {
		same := bytes.Equal(current, data)
		clear(current)
		if info, err := os.Lstat(path); same && err == nil && info.Mode().Perm() == 0600 {
			if stat, ok := info.Sys().(*syscall.Stat_t); ok && stat.Nlink == 1 {
				return nil
			}
		}
	}
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0700); err != nil {
		return fmt.Errorf("create capability file folder: %w", err)
	}
	file, err := os.CreateTemp(directory, ".capability-")
	if err != nil {
		return fmt.Errorf("write capability file %s: %w", path, err)
	}
	temporary := file.Name()
	defer func() {
		if removeErr := os.Remove(temporary); !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}()
	_, writeErr := file.Write(data)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return fmt.Errorf("write capability file %s: %w", path, err)
	}
	if err := os.Rename(temporary, path); err != nil {
		return fmt.Errorf("write capability file %s: %w", path, err)
	}
	folder, err := os.Open(directory)
	if err != nil {
		return err
	}
	return errors.Join(folder.Sync(), folder.Close())
}
