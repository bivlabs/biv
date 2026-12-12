package client

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) StartLogin(ctx context.Context, input protocol.LoginStart) (protocol.LoginInfo, error) {
	if protocol.ValidateAuthRoute(input.Provider, "oauth") != nil || protocol.ValidateAuthID(input.RequestID) != nil {
		return protocol.LoginInfo{}, protocol.ErrAuthInput
	}
	if !c.management {
		return protocol.LoginInfo{}, ErrManagement
	}
	input.OpenBrowser = true
	body, err := json.Marshal(input)
	if err != nil {
		return protocol.LoginInfo{}, protocol.ErrAuthInput
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/auth/logins", body)
	if err != nil {
		return protocol.LoginInfo{}, err
	}
	info, err := decodeLogin(data, "")
	if err != nil {
		return protocol.LoginInfo{}, err
	}
	if info.Provider != input.Provider {
		return protocol.LoginInfo{}, fmt.Errorf("%w: login provider", protocol.ErrProtocol)
	}
	return info, nil
}

func (c *Client) Login(ctx context.Context, id string) (protocol.LoginInfo, error) {
	return c.login(ctx, http.MethodGet, id)
}

func (c *Client) CancelLogin(ctx context.Context, id string) (protocol.LoginInfo, error) {
	return c.login(ctx, http.MethodDelete, id)
}

func (c *Client) login(ctx context.Context, method, id string) (protocol.LoginInfo, error) {
	if protocol.ValidateAuthID(id) != nil {
		return protocol.LoginInfo{}, protocol.ErrAuthInput
	}
	if err := c.authManagement(); err != nil {
		return protocol.LoginInfo{}, err
	}
	data, err := c.call(ctx, method, "/v1/auth/logins/"+id, nil)
	if err != nil {
		return protocol.LoginInfo{}, err
	}
	return decodeLogin(data, id)
}

func decodeLogin(data []byte, id string) (protocol.LoginInfo, error) {
	var info protocol.LoginInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return protocol.LoginInfo{}, fmt.Errorf("%w: login JSON", protocol.ErrProtocol)
	}
	if err := validateLogin(info, id); err != nil {
		return protocol.LoginInfo{}, err
	}
	return info, nil
}

func validateLogin(info protocol.LoginInfo, id string) error {
	if protocol.ValidateAuthID(info.LoginID) != nil || id != "" && info.LoginID != id ||
		protocol.ValidateAuthRoute(info.Provider, "oauth") != nil || info.Sequence == 0 {
		return fmt.Errorf("%w: login identity", protocol.ErrProtocol)
	}
	switch info.State {
	case "queued", "awaiting_authorization", "exchanging", "completed", "failed", "cancelled", "expired", "interrupted":
		return nil
	default:
		return fmt.Errorf("%w: login state", protocol.ErrProtocol)
	}
}

func (c *Client) LoginEvents(ctx context.Context, id string, after uint64, consume func(protocol.LoginEvent) error) (err error) {
	if protocol.ValidateAuthID(id) != nil || consume == nil {
		return protocol.ErrAuthInput
	}
	if err := c.authManagement(); err != nil {
		return err
	}
	response, err := c.request(ctx, http.MethodGet, "/v1/auth/logins/"+id+"/events?after="+strconv.FormatUint(after, 10), nil)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, response.Body.Close()) }()
	if err := checkResponse(response); err != nil {
		return err
	}
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 4096), 64<<10)
	for scanner.Scan() {
		var event protocol.LoginEvent
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			return fmt.Errorf("%w: login event JSON", protocol.ErrProtocol)
		}
		if err := validateLogin(event.Info, id); err != nil {
			return err
		}
		if event.Sequence <= after || event.Sequence != event.Info.Sequence {
			return fmt.Errorf("%w: login event sequence", protocol.ErrProtocol)
		}
		if err := consume(event); err != nil {
			return err
		}
		after = event.Sequence
		if event.Info.Terminal() {
			return nil
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("observe login events: %w", err)
	}
	return io.EOF
}
