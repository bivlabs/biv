package rpc_test

import (
	"os"
	"testing"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

func TestStorageActivatedRecorded(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	t.Setenv(activeBinary, activefixture.Build(t, "../../.."))
	t.Run("RecordedStartToEnd", TestRecordedStartToEnd)
	t.Run("RecordedSlowClient", TestRecordedSlowClient)
	t.Run("RecordedResume", TestRecordedResume)
	t.Run("RecordedError", TestRecordedError)
	t.Run("RecordedGates", TestRecordedGates)
}

const activeBinary = "BIV_TEST_ACTIVE_FIXTURE_BINARY"

type activeRecordingAccess struct {
	*access.Manager
	db *sqlite.DB
}

func fixtureConfig(t *testing.T, cfg core.Config) core.Config {
	t.Helper()
	if a, ok := cfg.Credentials.(activeRecordingAccess); ok {
		return activefixture.WithDatabase(t, cfg, a.db)
	}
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
