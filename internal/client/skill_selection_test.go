package client_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestResolveSkillsLocalSelectionsNeverReadSource(t *testing.T) {
	hash := strings.Repeat("AB", 32)
	pin := "workspace/sample@" + hash
	eight := make([]string, 8)
	eightRefs := make([]protocol.SkillRef, 8)
	for i := range eight {
		id := fmt.Sprintf("sample%d", i)
		eight[i] = "user/" + id + "@" + hash
		eightRefs[i] = protocol.SkillRef{Scope: "user", ID: id, SHA256: hash}
	}
	for _, tc := range []struct {
		name       string
		selections []string
		want       []protocol.SkillRef
		invalid    bool
	}{
		{"empty list", nil, nil, false},
		{"exact pin keeps case", []string{pin}, []protocol.SkillRef{{Scope: "workspace", ID: "sample", SHA256: hash}}, false},
		{"maximum eight", eight, eightRefs, false},
		{"same ID different scopes", []string{pin, "user/sample@" + hash}, []protocol.SkillRef{
			{Scope: "workspace", ID: "sample", SHA256: hash}, {Scope: "user", ID: "sample", SHA256: hash},
		}, false},
		{"duplicate with different digest", []string{pin, "workspace/sample@" + strings.Repeat("0", 64)}, nil, true},
		{"over limit", append(slices.Clone(eight), "Name"), nil, true},
		{"empty selector", []string{""}, nil, true},
		{"blank selector", []string{"  "}, nil, true},
		{"control character", []string{"Name\n"}, nil, true},
		{"invalid UTF8", []string{string([]byte{0xff})}, nil, true},
		{"malformed pin cannot become name", []string{"Name@bad"}, nil, true},
		{"missing digest", []string{"workspace/sample@"}, nil, true},
		{"extra separator", []string{pin + "@extra"}, nil, true},
		{"bad scoped selector", []string{"project/sample"}, nil, true},
		{"invalid scoped ID", []string{"workspace/../sample"}, nil, true},
		{"parse all before catalog", []string{"Name", "user/sample@bad"}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := client.ResolveSkills(t.Context(), nil, "/work", tc.selections)
			if tc.invalid {
				if !errors.Is(err, protocol.ErrInvalid) || got != nil {
					t.Fatalf("got refs=%+v error=%v; want invalid without partial refs", got, err)
				}
			} else if err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("got refs=%+v error=%v; want %+v", got, err, tc.want)
			}
		})
	}
}
