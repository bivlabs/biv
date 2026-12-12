package server_test

import (
	"os"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

func TestStorageActivatedHTTP(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	t.Setenv(activeBinary, activefixture.Build(t, "../.."))
	t.Run("StorageCharacterizationHTTPSessionList", TestStorageCharacterizationHTTPSessionList)
	t.Run("StorageCharacterizationHTTPJournalHistory", TestStorageCharacterizationHTTPJournalHistory)
	t.Run("StorageCharacterizationHTTPConversationSearchGrant", TestStorageCharacterizationHTTPConversationSearchGrant)
}

const activeBinary = "BIV_TEST_ACTIVE_FIXTURE_BINARY"

func fixtureConfig(t *testing.T, cfg core.Config) core.Config {
	t.Helper()
	if bin := os.Getenv(activeBinary); bin != "" {
		return activefixture.Config(t, cfg, bin)
	}
	return cfg
}
