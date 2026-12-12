package activation

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"syscall"
	"time"
)

type Connection struct {
	registrationPath string
	defaultSocket    string
	gate             chan struct{}
	resolved         bool
	registration     *Registration
	socket           string
	prepared         bool
}

func New(registrationPath, defaultSocket string) *Connection {
	connection := &Connection{registrationPath: registrationPath, defaultSocket: defaultSocket,
		gate: make(chan struct{}, 1)}
	connection.gate <- struct{}{}
	return connection
}

func (c *Connection) resolve() error {
	if c.resolved {
		return nil
	}
	registration, err := ReadRegistration(c.registrationPath)
	if err != nil {
		return err
	}
	c.registration, c.socket = registration, c.defaultSocket
	if registration != nil {
		c.socket = filepath.Join(registration.Directory, "core.sock")
	}
	c.resolved = true
	return nil
}

func (c *Connection) Endpoint(ctx context.Context) (string, error) {
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-c.gate:
	}
	defer func() { c.gate <- struct{}{} }()
	if err := c.resolve(); err != nil {
		return "", err
	}
	return c.socket, nil
}

func (c *Connection) Capability(ctx context.Context) (string, error) {
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-c.gate:
	}
	defer func() { c.gate <- struct{}{} }()
	if err := c.resolve(); err != nil {
		return "", err
	}
	if c.registration == nil {
		return "", nil
	}
	return ReadCapability(c.registration.CapabilityFile, c.socket)
}

func (c *Connection) ManagementConfigured(ctx context.Context) (bool, error) {
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-c.gate:
	}
	defer func() { c.gate <- struct{}{} }()
	if err := c.resolve(); err != nil {
		return false, err
	}
	return c.registration != nil && c.registration.ManagementCapabilityFile != "", nil
}

func (c *Connection) ManagementCapability(ctx context.Context) (string, error) {
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-c.gate:
	}
	defer func() { c.gate <- struct{}{} }()
	if err := c.resolve(); err != nil {
		return "", err
	}
	if c.registration == nil || c.registration.ManagementCapabilityFile == "" {
		return "", ErrCapability
	}
	return ReadCapability(c.registration.ManagementCapabilityFile, c.socket)
}

func (c *Connection) MarkPrepared(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.gate:
	}
	defer func() { c.gate <- struct{}{} }()
	if err := c.resolve(); err != nil {
		return err
	}
	c.prepared = true
	return nil
}

func (c *Connection) prepare(ctx context.Context, force bool) (string, bool, error) {
	select {
	case <-ctx.Done():
		return "", false, ctx.Err()
	case <-c.gate:
	}
	defer func() { c.gate <- struct{}{} }()
	if err := c.resolve(); err != nil {
		return "", false, err
	}
	if c.registration == nil {
		return c.socket, false, nil
	}
	if force {
		c.prepared = false
	}
	if !c.prepared {
		if err := Prepare(ctx, *c.registration); err != nil {
			return c.socket, true, err
		}
		c.prepared = true
	}
	return c.socket, true, nil
}

func (c *Connection) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	socket, registered, err := c.prepare(ctx, false)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err == nil || !registered || ctx.Err() != nil ||
		(!errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ECONNREFUSED)) {
		return conn, err
	}
	if _, _, prepareErr := c.prepare(ctx, true); prepareErr != nil {
		return nil, prepareErr
	}
	return dialer.DialContext(ctx, "unix", socket)
}
