package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) Models(ctx context.Context, query protocol.ModelCatalogQuery) (protocol.ModelCatalog, error) {
	if err := query.Validate(); err != nil {
		return protocol.ModelCatalog{}, err
	}
	values := url.Values{"provider": {query.Provider}, "auth": {query.Auth}}
	data, err := c.call(ctx, http.MethodGet, "/v1/models/catalog?"+values.Encode(), nil)
	if err != nil {
		return protocol.ModelCatalog{}, err
	}
	var catalog protocol.ModelCatalog
	if err := json.Unmarshal(data, &catalog); err != nil {
		return protocol.ModelCatalog{}, err
	}
	if catalog.Provider != query.Provider || catalog.Auth != query.Auth {
		return protocol.ModelCatalog{}, fmt.Errorf("%w: model catalog belongs to a different account route", protocol.ErrProtocol)
	}
	return catalog, nil
}
