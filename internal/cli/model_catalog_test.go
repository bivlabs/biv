package cli_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestModelCatalogRefreshesAndPreservesAccountMetadata(t *testing.T) {
	var revision atomic.Int32
	payload := func(n int32) string {
		return fmt.Sprintf(`{"provider":"openai","auth":"oauth","source":"fixture","models":[`+
			`{"provider":"openai","auth":"oauth","requested_model":"model-%d","model":"model-%d",`+
			`"source":"fixture","display_name":"Available model","priority":2,"visibility":"list",`+
			`"default_reasoning_effort":"low","reasoning_efforts":["low","high"],"native":{"extra":9007199254740993}}],`+
			`"native":{"revision":%d},"roster":["unlisted","model-%d"],"future":{"exact":9007199254740993}}`, n, n, n, n)
	}
	h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models/catalog" ||
			r.URL.Query().Get("provider") != "openai" || r.URL.Query().Get("auth") != "oauth" ||
			len(r.URL.Query()) != 2 {
			t.Errorf("catalog route changed: %s %s", r.Method, r.URL)
		}
		sendJSON(t, w, payload(revision.Add(1)))
	})
	c := client.New(h.socket)
	for n := int32(1); n <= 2; n++ {
		catalog, err := c.Models(bounded(t), protocol.ModelCatalogQuery{Provider: "openai", Auth: "oauth"})
		if err != nil {
			t.Fatal(err)
		}
		if len(catalog.Models) != 1 || catalog.Models[0].Model != fmt.Sprintf("model-%d", n) ||
			catalog.Models[0].DefaultReasoningEffort != "low" ||
			strings.Join(catalog.Models[0].ReasoningEfforts, ",") != "low,high" ||
			strings.Join(catalog.Roster, ",") != fmt.Sprintf("unlisted,model-%d", n) {
			t.Fatalf("fresh selectable metadata was lost: %+v", catalog)
		}
		data, err := json.Marshal(catalog)
		if err != nil {
			t.Fatal(err)
		}
		equalJSON(t, data, payload(n))
	}
}

func TestModelCatalogRejectsIncompleteOrCrossAccountResults(t *testing.T) {
	item := `{"provider":"openai","auth":"oauth","requested_model":"m","model":"m","source":"fixture","native":{}}`
	base := `{"provider":"openai","auth":"oauth","source":"fixture","models":[` + item + `],"native":{}}`
	for _, tc := range []struct{ name, body string }{
		{"other account", strings.ReplaceAll(base, `"oauth"`, `"api-key"`)},
		{"mixed accounts", strings.Replace(base, item, strings.Replace(item, `"oauth"`, `"api-key"`, 1), 1)},
		{"duplicate identity", strings.Replace(base, item, item+","+item, 1)},
		{"missing models", `{"provider":"openai","auth":"oauth","source":"fixture","native":{}}`},
		{"missing native", `{"provider":"openai","auth":"oauth","source":"fixture","models":[]}`},
		{"duplicate roster", strings.TrimSuffix(base, "}") + `,"roster":["m","m"]}`},
		{"empty roster ID", strings.TrimSuffix(base, "}") + `,"roster":[""]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
				sendJSON(t, w, tc.body)
			})
			_, err := client.New(h.socket).Models(bounded(t), protocol.ModelCatalogQuery{Provider: "openai", Auth: "oauth"})
			if !errors.Is(err, protocol.ErrProtocol) {
				t.Fatalf("invalid catalog accepted: %v", err)
			}
		})
	}
}
