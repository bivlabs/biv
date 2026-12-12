package cli

import (
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/policy"
	"github.com/bivlabs/biv/core/internal/server"
)

func (c command) policy(args []string) error {
	if len(args) == 0 || args[0] != "list" && args[0] != "install" ||
		args[0] == "list" && len(args) != 1 || args[0] == "install" && len(args) != 2 {
		return errUsage
	}
	if err := server.Prepare(c.directory); err != nil {
		return err
	}
	registry, err := policy.Open(filepath.Join(c.directory, "policies"))
	if err != nil {
		return err
	}
	if args[0] == "install" {
		path, err := filepath.Abs(args[1])
		if err != nil {
			return err
		}
		artifact, err := registry.Install(path)
		if err != nil {
			return err
		}
		return c.print(artifact)
	}
	artifacts, err := registry.List()
	if err != nil {
		return err
	}
	return c.print(artifacts)
}
