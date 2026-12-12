package mcpoauth

import (
	"context"
	"errors"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

func endpoint(raw string, local bool) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" ||
		(u.Scheme != "https" && !(local && u.Scheme == "http" && loopback(u))) {
		return nil, errors.New("sign-in needs an HTTPS address or a local loopback address")
	}
	return u, nil
}

func loopback(u *url.URL) bool {
	return net.ParseIP(u.Hostname()).IsLoopback() || strings.EqualFold(u.Hostname(), "localhost")
}

type discovery struct {
	meta   *oauthex.AuthServerMeta
	scopes []string
}

func (s *Source) discover(ctx context.Context, resource string, headers []string) (discovery, error) {
	u, err := endpoint(resource, true)
	if err != nil {
		return discovery{}, err
	}
	challenges, err := oauthex.ParseWWWAuthenticate(headers)
	if err != nil {
		return discovery{}, errors.New("the service returned an invalid sign-in challenge")
	}
	var metadata string
	var scopes []string
	bearer := false
	for _, c := range challenges {
		if c.Scheme == "bearer" {
			bearer = true
			metadata = c.Params["resource_metadata"]
			scopes = strings.Fields(c.Params["scope"])
			break
		}
	}
	if len(challenges) != 0 && !bearer {
		return discovery{}, errors.New("this service did not offer bearer sign-in")
	}
	const wellKnown = "/.well-known/oauth-protected-resource"
	advertised := metadata != ""
	if !advertised {
		metadata = u.Scheme + "://" + u.Host + wellKnown + strings.TrimSuffix(u.EscapedPath(), "/")
	}
	if _, err := endpoint(metadata, loopback(u)); err != nil {
		return discovery{}, err
	}
	prm, err := oauthex.GetProtectedResourceMetadata(ctx, metadata, resource, s.client)
	rootMetadata := u.Scheme + "://" + u.Host + wellKnown
	if err != nil && !advertised && metadata != rootMetadata && ctx.Err() == nil {
		prm, err = oauthex.GetProtectedResourceMetadata(ctx, rootMetadata, resource, s.client)
	}
	if err != nil || len(prm.AuthorizationServers) == 0 {
		return discovery{}, errors.New("could not verify the sign-in metadata for this service address")
	}
	issuer := prm.AuthorizationServers[0]
	if _, err := endpoint(issuer, loopback(u)); err != nil {
		return discovery{}, err
	}
	meta, err := auth.GetAuthServerMetadata(ctx, issuer, s.client)
	if err != nil || meta == nil || meta.Issuer != issuer || !slices.Contains(meta.CodeChallengeMethodsSupported, "S256") {
		return discovery{}, errors.New("could not verify an authorization server supporting secure sign-in (PKCE S256)")
	}
	if meta.RegistrationEndpoint == "" {
		return discovery{}, errors.New("this service does not register apps automatically; ask its administrator for a client ID")
	}
	for _, raw := range []string{meta.AuthorizationEndpoint, meta.TokenEndpoint, meta.RegistrationEndpoint} {
		if _, err := endpoint(raw, loopback(u)); err != nil {
			return discovery{}, err
		}
	}
	if len(scopes) == 0 {
		scopes = prm.ScopesSupported
	}
	if slices.Contains(meta.ScopesSupported, "offline_access") && !slices.Contains(scopes, "offline_access") {
		scopes = append(scopes, "offline_access")
	}
	return discovery{meta, scopes}, nil
}

func (s *Source) register(ctx context.Context, d discovery, redirect string) (string, error) {
	r, err := oauthex.RegisterClient(ctx, d.meta.RegistrationEndpoint, &oauthex.ClientRegistrationMetadata{
		ClientName: "Biv", ApplicationType: "native", RedirectURIs: []string{redirect},
		ResponseTypes: []string{"code"}, GrantTypes: []string{"authorization_code", "refresh_token"},
		TokenEndpointAuthMethod: "none", Scope: strings.Join(d.scopes, " "),
	}, s.client)
	if err != nil || r.ClientSecret != "" || (r.TokenEndpointAuthMethod != "" && r.TokenEndpointAuthMethod != "none") {
		return "", errors.New("the authorization server could not register Biv as a public client")
	}
	return r.ClientID, nil
}
