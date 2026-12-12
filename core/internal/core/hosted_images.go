package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

func (r runTools) imageGeneration(ctx context.Context, backend provider.Backend, executor tools.Executor) bool {
	if !r.canGenerateImage(ctx, backend, executor) {
		return false
	}
	if r.run.Request.Loop.Version != 1 {
		return true
	}
	j, err := r.activeJournal()
	if err != nil {
		return false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	l := &j.index.loop
	return l.kind == looprules.Change && (!l.plan.NeedsPlanPage || l.hasPage)
}

func (r runTools) canGenerateImage(ctx context.Context, backend provider.Backend, executor tools.Executor) bool {
	request := r.run.Request
	generator, ok := backend.(provider.ImageGenerator)
	if !ok || !hostedAllowed(request, "image_generation") || request.Provider != provider.OpenAI || request.Auth != provider.OAuth ||
		request.Mode != "work" || !request.AllowWrite || actionPolicy(request.ApprovalPolicy, "") == "ask" ||
		request.Goal != nil && request.Goal.Purpose == memoryReflectionPurpose ||
		!generator.HostsImageGeneration(request.Auth) {
		return false
	}
	_, err := executor.GeneratedDirectory(ctx)
	return err == nil
}

type generatedImageResult struct {
	Status string `json:"status"`
	Path   string `json:"path,omitempty"`
	*images.Ref
	FileSaved bool   `json:"file_saved"`
	Outcome   string `json:"outcome,omitempty"`
	Error     string `json:"error,omitempty"`
}

func (r runTools) persistHostedImage(ctx context.Context, executor tools.Executor, call provider.HostedCall) (provider.HostedCall, error) {
	result := generatedImageResult{Status: "failed"}
	var loopRefusal bool
	persist := func() error {
		backend, err := r.engine.routes.Backend(ctx, r.run.Request.Provider, r.run.Request.Auth)
		if err != nil {
			return err
		}
		if !r.canGenerateImage(ctx, backend, executor) {
			return fmt.Errorf("%w: hosted image generation is not permitted on this run", tools.ErrPermission)
		}
		if call.Failed || len(call.Image) == 0 {
			return errors.New("the provider did not complete image generation")
		}
		ref, err := images.Inspect(call.Image)
		if err != nil {
			return err
		}
		if r.run.Request.Loop.Version == 1 {
			err := confirmWork(ctx, r, call.Call, registry.WriteGrant)
			if err == nil {
				err = r.checkLoop(ctx, call.Call, registry.WriteGrant)
			}
			if err != nil {
				loopRefusal = errors.Is(err, tools.ErrPermission)
				return err
			}
		}
		directory, err := executor.GeneratedDirectory(ctx)
		if err != nil {
			return err
		}
		extension := ".png"
		if ref.MediaType == "image/jpeg" {
			extension = ".jpg"
		}
		name := fmt.Sprintf("%s-%.16x%s", r.run.ID, sha256.Sum256([]byte(call.Call.ID)), extension)
		result.Path, ref.Name = filepath.ToSlash(filepath.Join(directory, name)), name
		result.Ref = &ref
		release, err := r.engine.claimEffect(r.run)
		if err != nil {
			return err
		}
		defer release()
		j, err := r.activeJournal()
		if err != nil {
			return err
		}
		r.engine.observeFileWrites(ctx, j, r.run, &executor, true)
		result.FileSaved, err = executor.CreateFile(ctx, tools.GeneratedFile{
			CallID: call.Call.ID, Path: result.Path, Data: call.Image})
		result.Outcome = "not_applied"
		if result.FileSaved {
			result.Outcome = "unknown"
			if err == nil {
				result.Outcome = "applied"
			}
		}
		if err != nil {
			return err
		}
		ref, err = r.engine.Images.PutScoped(ctx, r.run.Request.Workspace, name, call.Image)
		if err != nil {
			return fmt.Errorf("file saved but image storage failed: %w", err)
		}
		call.ResultImages = []images.Ref{ref}
		result.Ref, result.Status = &ref, "completed"
		return nil
	}
	err := persist()
	if err != nil {
		result.Error = err.Error()
	}
	call.Image, call.Failed = nil, err != nil
	encoded, encodeErr := json.Marshal(result)
	call.Result = string(encoded)
	if loopRefusal {
		return call, encodeErr
	}
	if err != nil && result.Path != "" {
		err = fmt.Errorf("generated image %s (%s): %w", result.Path, result.Outcome, err)
	}
	return call, errors.Join(err, encodeErr)
}
