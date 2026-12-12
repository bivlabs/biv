package cli

import (
	"context"
	"flag"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/remote"
)

func (c command) remote(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "connect" {
		return errUsage
	}
	flags := flag.NewFlagSet("remote connect", flag.ContinueOnError)
	flags.SetOutput(c.io.Err)
	o := remote.Options{Stderr: c.io.Err}
	flags.StringVar(&o.Host, "host", "", "explicit [user@]hostname or IP; SSH config aliases are not read")
	flags.IntVar(&o.Port, "port", 22, "SSH server port")
	flags.StringVar(&o.RemoteSocket, "remote-socket", "", "absolute socket of an already-running remote Biv Core")
	flags.StringVar(&o.SocketDirectory, "socket-dir", filepath.Join(c.directory, "remotes"), "private local directory for connection sockets")
	flags.StringVar(&o.Identity, "identity", "", "optional absolute SSH identity path; read only by OpenSSH")
	flags.StringVar(&o.KnownHosts, "known-hosts", "", "optional absolute trusted known_hosts path; never auto-enrolled")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errUsage
	}
	return remote.Connect(ctx, o, func(status remote.Status) error { return c.print(status) })
}
