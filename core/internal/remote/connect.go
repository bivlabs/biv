package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bivlabs/biv/core/internal/client"
)

type Options struct {
	Host            string
	Port            int
	RemoteSocket    string
	SocketDirectory string
	Identity        string
	KnownHosts      string
	Stderr          io.Writer
}

type Status struct {
	State        string `json:"state"`
	Host         string `json:"host"`
	Port         int    `json:"port"`
	RemoteSocket string `json:"remote_socket"`
	LocalSocket  string `json:"local_socket"`
	RemotePID    int    `json:"remote_pid,omitempty"`
	Version      int    `json:"version,omitempty"`
}

var hostPart = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

func (o Options) validate() error {
	host := o.Host
	if user, name, ok := strings.Cut(host, "@"); ok {
		if !hostPart.MatchString(user) {
			return errors.New("remote host needs a valid explicit user")
		}
		host = name
	}
	if !hostPart.MatchString(host) && net.ParseIP(host) == nil {
		return errors.New("remote host must be [user@]hostname or an IP address")
	}
	if o.Port < 1 || o.Port > 65535 {
		return errors.New("remote SSH port must be 1..65535")
	}
	for _, path := range []string{o.RemoteSocket, o.SocketDirectory} {
		if !filepath.IsAbs(path) || strings.ContainsAny(path, ":\x00\r\n\\") {
			return errors.New("remote and local socket paths must be absolute without colons, backslashes or control characters")
		}
	}
	for _, path := range []string{o.Identity, o.KnownHosts} {
		if path != "" && (!filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n")) {
			return errors.New("SSH identity and known-hosts paths must be absolute")
		}
	}
	return nil
}

func (o Options) arguments(socket string) []string {
	args := []string{"-F", "none", "-N", "-T", "-n", "-a", "-x",
		"-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
		"-o", "ExitOnForwardFailure=yes", "-o", "StreamLocalBindMask=0177",
		"-o", "StreamLocalBindUnlink=no", "-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3", "-o", "ConnectTimeout=10",
		"-p", strconv.Itoa(o.Port)}
	if o.Identity != "" {
		args = append(args, "-o", "IdentitiesOnly=yes", "-i", o.Identity)
	}
	if o.KnownHosts != "" {
		args = append(args, "-o", "UserKnownHostsFile="+strconv.Quote(o.KnownHosts))
	}
	return append(args, "-L", socket+":"+o.RemoteSocket, o.Host)
}

func Connect(ctx context.Context, options Options, emit func(Status) error) error {
	return connect(ctx, options, emit, func(ctx context.Context, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "/usr/bin/ssh", args...)
	})
}

func connect(ctx context.Context, options Options, emit func(Status) error,
	command func(context.Context, ...string) *exec.Cmd) (result error) {
	if err := options.validate(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(options.SocketDirectory, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(options.SocketDirectory)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("remote socket directory must be a private real directory (mode 0700)")
	}
	directory, err := os.MkdirTemp(options.SocketDirectory, "link-")
	if err != nil {
		return err
	}
	socket := filepath.Join(directory, "core.sock")
	defer func() {
		if info, err := os.Lstat(socket); err == nil {
			if info.Mode()&os.ModeSocket != 0 {
				result = errors.Join(result, os.Remove(socket))
			} else {
				result = errors.Join(result, errors.New("unexpected file at local socket path; left untouched"))
			}
		} else if !os.IsNotExist(err) {
			result = errors.Join(result, err)
		}
		result = errors.Join(result, os.Remove(directory))
	}()
	status := Status{State: "connecting", Host: options.Host, Port: options.Port,
		RemoteSocket: options.RemoteSocket, LocalSocket: socket}
	if err := emit(status); err != nil {
		return err
	}
	linkCtx, stop := context.WithCancel(ctx)
	defer stop()
	cmd := command(linkCtx, options.arguments(socket)...)
	cmd.Stderr = options.Stderr
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start SSH socket connection: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	waited := false
	defer func() {
		if !waited {
			stop()
			<-exited
		}
	}()
	c := client.New(socket)
	readyCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var lastError error
	for {
		var health struct {
			Product string `json:"product"`
			Version int    `json:"version"`
			PID     int    `json:"pid"`
		}
		probeCtx, done := context.WithTimeout(readyCtx, 500*time.Millisecond)
		err := c.Call(probeCtx, http.MethodGet, "/v1/health", nil, &health)
		done()
		if err == nil {
			if health.Product != "biv-core" || health.Version != 1 || health.PID < 1 {
				return errors.New("forwarded endpoint is not a Biv Core v1 core")
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			select {
			case err := <-exited:
				waited = true
				return fmt.Errorf("SSH ended during core readiness: %w", ended(err))
			default:
			}
			status.State, status.RemotePID, status.Version = "connected", health.PID, health.Version
			if err := emit(status); err != nil {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case err := <-exited:
				waited = true
				return fmt.Errorf("SSH connection ended; remote runs were not cancelled: %w", ended(err))
			}
		}
		lastError = err
		if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
			return fmt.Errorf("forwarded socket did not reach the selected core: %w", err)
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case err := <-exited:
			timer.Stop()
			waited = true
			return fmt.Errorf("SSH connection failed before core readiness: %w", ended(err))
		case <-readyCtx.Done():
			timer.Stop()
			return fmt.Errorf("remote core did not become reachable; start it explicitly on the selected host: %w",
				errors.Join(readyCtx.Err(), lastError))
		case <-timer.C:
		}
	}
}

func ended(err error) error {
	if err == nil {
		return errors.New("SSH exited without an active connection")
	}
	return err
}
