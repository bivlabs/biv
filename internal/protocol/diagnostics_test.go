package protocol

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestParseDiagnosticFeatures(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  []string
	}{
		{"", []string{"auth"}},
		{"auth", []string{"auth"}},
		{"none", []string{}},
		{"all", []string{"auth", "skills", "lsp", "browser"}},
		{"browser, skills,auth", []string{"auth", "skills", "browser"}},
		{"lsp,skills", []string{"skills", "lsp"}},
	} {
		t.Run(tc.input, func(t *testing.T) {
			got, err := ParseDiagnosticFeatures(tc.input)
			if err != nil || got == nil || !slices.Equal(got, tc.want) {
				t.Fatalf("parse %q: %v %v", tc.input, got, err)
			}
		})
	}
	for _, input := range []string{"auth,auth", "all,auth", "none,lsp", "skills,", ",", "AUTH", "private-token", strings.Repeat("x", 257)} {
		if _, err := ParseDiagnosticFeatures(input); err == nil || strings.Contains(err.Error(), "private-token") {
			t.Fatalf("invalid input accepted or echoed: %q: %v", input, err)
		}
	}
}

func TestDiagnosticJSONOnlyPreservesTypedPublicFields(t *testing.T) {
	var report DoctorReport
	if err := json.Unmarshal([]byte(`{
		"workspace":"/fixture","client_version":"development","selected_features":[],
		"token":"private-secret","authorization_url":"https://secret.invalid",
		"checks":[{"id":"auth","status":"not_checked","observed":{
			"token":"private-secret","account_id":"private-account",
			"authentication":[{"provider":"openai","mode":"oauth","state":"not_checked","binding_id":"private-binding"}]
		},"reason":"auth_permission_required","remedy":""}]
	}`), &report); err != nil {
		t.Fatal(err)
	}
	var marshaler json.Marshaler = report
	data, err := marshaler.MarshalJSON()
	if err != nil || strings.Contains(string(data), "private-") || strings.Contains(string(data), "https://") {
		t.Fatalf("raw diagnostics escaped typed boundary: %s %v", data, err)
	}
	if strings.Contains(string(data), `"configured":false`) || !strings.Contains(string(data), `"selected_features":[]`) {
		t.Fatalf("unknown auth presence or empty feature selection changed: %s", data)
	}
}

func TestDoctorCatalogEntryTakesFeatures(t *testing.T) {
	for _, spec := range CommandCatalog() {
		if spec.CLI.Name == "doctor" {
			if spec.CLI.Arguments != "[--json] [--workspace PATH] [--features LIST]" {
				t.Fatalf("doctor catalog drift: %+v", spec)
			}
			return
		}
	}
	t.Fatal("doctor missing from command catalog")
}
