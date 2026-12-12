package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bivlabs/biv/internal/protocol"
)

func ReadImport(path string) (string, []byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", nil, fmt.Errorf("the file could not be read: %w", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, protocol.MaxSessionImportBytes+1))
	switch {
	case err != nil:
		return "", nil, fmt.Errorf("the file could not be read: %w", err)
	case len(data) == 0:
		return "", nil, errors.New("the file is empty")
	case len(data) > protocol.MaxSessionImportBytes:
		return "", nil, errors.New("the file is larger than 16 MiB")
	}
	return filepath.Base(path), data, nil
}

func (c command) importSession(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("import", flag.ContinueOnError)
	workspace := flags.String("workspace", ".", "workspace the new session belongs to")
	path := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		path, args = args[0], args[1:]
	}
	if err := parse(flags, args, c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if rest := flags.Args(); path == "" && len(rest) == 1 {
		path = rest[0]
	} else if path == "" || len(rest) != 0 {
		return errUsage
	}
	absolute, err := filepath.Abs(*workspace)
	if err != nil {
		return fmt.Errorf("resolve workspace: %w", err)
	}
	name, data, err := ReadImport(path)
	if err != nil {
		return err
	}
	imported, err := c.client.ImportSession(ctx, absolute, rand.Text(), name, data)
	if err != nil {
		return err
	}
	fmt.Fprintln(c.io.Err, imported.Import.Words())
	_, err = fmt.Fprintln(c.io.Out, imported.SessionID)
	return err
}
