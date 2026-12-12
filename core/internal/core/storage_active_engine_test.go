package core_test

import (
	"os"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

func TestStorageActivatedEngine(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	t.Setenv(activeBinary, activefixture.Build(t, "../.."))
	t.Run("ToolOfferCharacterization", TestToolOfferCharacterization)
	t.Run("GoalToolOfferCharacterization", TestGoalToolOfferCharacterization)
	t.Run("ChildToolOfferCharacterization", TestChildToolOfferCharacterization)
	t.Run("GoalReflectionToolOfferCharacterization", TestGoalReflectionToolOfferCharacterization)
	t.Run("ToolFailureCharacterization", TestToolFailureCharacterization)
	t.Run("MalformedToolCallBetweenValidReads", TestMalformedToolCallBetweenValidReads)
	t.Run("ToolJournalCompatReopenAndExport", TestToolJournalCompatReopenAndExport)
	t.Run("StorageCharacterizationConversationSearch", TestStorageCharacterizationConversationSearch)
	t.Run("StorageCharacterizationConversationSearchBudgets", TestStorageCharacterizationConversationSearchBudgets)
}

const activeBinary = "BIV_TEST_ACTIVE_FIXTURE_BINARY"

func fixtureConfig(t *testing.T, cfg core.Config) core.Config {
	t.Helper()
	if bin := os.Getenv(activeBinary); bin != "" {
		return activefixture.Config(t, cfg, bin)
	}
	return cfg
}

func shortFixtureDir(t *testing.T, prefix string) string {
	t.Helper()
	if os.Getenv(activeBinary) != "" {
		return t.TempDir()
	}
	dir, err := os.MkdirTemp("/tmp", prefix)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return dir
}
