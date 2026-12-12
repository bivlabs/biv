package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestSkillRootManagementDoesNotOpenTaskOrCatalogAuthority(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		allowed      bool
	}{
		{http.MethodPost, "/v1/skills/reload", true},
		{http.MethodGet, "/v1/skills/reload", false},
		{http.MethodDelete, "/v1/skills/reload", false},
		{http.MethodPost, "/v1/skills/reload/other", false},
		{http.MethodPost, "/v1/runs", false},
		{http.MethodGet, "/v1/skills/check?workspace=/fixture", false},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			credentials, requests := 0, 0
			c := NewManagementWithCapability(nil, func(context.Context) (string, error) {
				credentials++
				return "operator-fixture", nil
			})
			c.http.Transport = authRoundTripper(func(r *http.Request) (*http.Response, error) {
				requests++
				if r.GetBody != nil || r.Header.Get("Authorization") != "Bearer operator-fixture" {
					t.Error("operator change was replayable or lacked its explicit authority")
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}")), Header: make(http.Header)}, nil
			})
			_, err := c.call(t.Context(), tc.method, tc.path, []byte(`{"workspace":"/fixture"}`))
			if tc.allowed {
				if err != nil || credentials != 1 || requests != 1 {
					t.Fatalf("explicit root operation failed: %v credentials=%d requests=%d", err, credentials, requests)
				}
			} else if !errors.Is(err, ErrManagement) || credentials != 0 || requests != 0 {
				t.Fatalf("management authority escaped before local rejection: %v credentials=%d requests=%d", err, credentials, requests)
			}
		})
	}
}
