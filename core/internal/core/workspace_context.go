package core

import (
	"context"
	"time"

	"github.com/bivlabs/biv/core/internal/tools"
)

func workspaceContext(ctx context.Context, workspace, system string, now time.Time) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	line := "\n\nWorkspace: " + workspace + ". Tool paths are relative to it; a working directory reported elsewhere " +
		"belongs to the model harness, not this workspace."
	switch root, branch, ok := tools.GitWorkTree(ctx, workspace); {
	case !ok:
		line += " Git: no work tree found."
	case branch == "":
		line += " Git: in the work tree " + root + "."
	default:
		line += " Git: in the work tree " + root + ", branch " + branch + "."
	}
	line += " Today: " + now.In(time.Local).Format("2006-01-02 (MST, -07:00)") + "."
	return system + line
}
