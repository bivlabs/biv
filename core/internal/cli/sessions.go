package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/bivlabs/biv/core/internal/core"
)

func (c command) sessions(ctx context.Context, args []string) (err error) {
	if len(args) == 0 || args[0] != "import" {
		return errUsage
	}
	var file, workspace string
	for i := 1; i < len(args); i++ {
		switch {
		case args[i] == "--workspace" && i+1 < len(args):
			i++
			workspace = args[i]
		case strings.HasPrefix(args[i], "--workspace="):
			workspace = strings.TrimPrefix(args[i], "--workspace=")
		case file == "" && args[i] != "" && !strings.HasPrefix(args[i], "-"):
			file = args[i]
		default:
			return errUsage
		}
	}
	if file == "" || workspace == "" {
		return errUsage
	}
	absolute, err := filepath.Abs(workspace)
	if err != nil {
		return err
	}
	body, err := os.Open(file)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, body.Close()) }()
	query := url.Values{"workspace": {absolute}, "file": {filepath.Base(file)}, "request_id": {"import-" + rand.Text()}}
	var root core.Run
	upload := struct{ io.Reader }{body}
	if err := c.client.Send(ctx, http.MethodPost, "/v1/sessions/import?"+query.Encode(), "application/x-ndjson", upload, &root); err != nil {
		return err
	}
	_, err = fmt.Fprintln(c.io.Out, root.SessionID)
	return err
}
