package anthropic_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestModelCatalogEmptyPageIsACompleteEmptyObservation(t *testing.T) {
	client := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
		if _, err := fmt.Fprint(w, `{"data":[],"has_more":false,"first_id":null,"last_id":null,"unknown":true}`); err != nil {
			t.Error(err)
		}
	})
	catalog, err := client.ModelCatalog(t.Context(), input(provider.APIKey).Credential)
	if err != nil || catalog.Models == nil || len(catalog.Models) != 0 ||
		string(catalog.Native) != `[{"data":[],"has_more":false,"first_id":null,"last_id":null,"unknown":true}]` {
		t.Fatalf("empty page did not retain its completeness and provenance: %+v %v", catalog, err)
	}
}

func TestModelInspectionRetainsAdditiveDisplayMetadata(t *testing.T) {
	body := `{"id":"canonical","type":"model","display_name":"Advertised model","description":"Provider description","future":true}`
	client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if _, err := fmt.Fprint(w, body); err != nil {
			t.Error(err)
		}
	})
	info, err := client.DescribeModel(t.Context(), "alias", input(provider.APIKey).Credential)
	if err != nil || info.Model != "canonical" || info.RequestedModel != "alias" ||
		info.DisplayName != "Advertised model" || info.Description != "Provider description" ||
		info.Source != "anthropic.models.retrieve" || string(info.Native) != body {
		t.Fatalf("inspection lost display metadata or alias provenance: %+v %v", info, err)
	}
}
