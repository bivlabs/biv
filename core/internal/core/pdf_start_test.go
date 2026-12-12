package core_test

import (
	"context"
	"os"
	"testing"

	"github.com/bivlabs/biv/core/internal/documents"
)

func TestMain(m *testing.M) {
	go func() {
		_, _ = documents.Read(context.Background(), pdfPages("start"), documents.Request{})
	}()
	os.Exit(m.Run())
}
