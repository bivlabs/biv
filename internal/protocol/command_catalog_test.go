package protocol

import (
	"slices"
	"testing"
)

func TestModelsCatalogEntryOffersItsSubcommands(t *testing.T) {
	for _, spec := range CommandCatalog() {
		if spec.CLI.Name == "models" {
			if len(spec.CLI.Values) != 2 ||
				!slices.Equal(spec.CLI.Values[0], []string{"slots", "default"}) || !slices.Equal(spec.CLI.Values[1], []string{"set"}) {
				t.Fatalf("models catalog drift: %+v", spec)
			}
			return
		}
	}
	t.Fatal("models missing from command catalog")
}
