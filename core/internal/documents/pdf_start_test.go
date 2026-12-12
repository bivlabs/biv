package documents

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klippa-app/go-pdfium"
)

func TestReadPDFReturnsWhenItsContextEndsDuringTheReaderStart(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "cjk.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	actual := startPDFium
	pdfReader.Lock()
	previous := pdfReader.pool
	pdfReader.pool = nil
	pdfReader.Unlock()
	if previous != nil {
		if err := previous.Close(); err != nil {
			t.Fatal(err)
		}
	}
	held, outcome := make(chan struct{}), make(chan error)
	var starts atomic.Int32
	startPDFium = func() (pdfium.Pool, error) {
		if starts.Add(1) == 1 {
			close(held)
			if err := <-outcome; err != nil {
				return nil, err
			}
		}
		return actual()
	}
	t.Cleanup(func() { startPDFium = actual })

	cancelled, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() {
		_, err := Read(cancelled, data, Request{})
		result <- err
	}()
	<-held
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("a read cancelled during the start: %v", err)
	}
	expired, stop := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer stop()
	if _, err := Read(expired, data, Request{}); !errors.Is(err, context.DeadlineExceeded) || starts.Load() != 1 {
		t.Fatalf("a read past its deadline during the start: %v after %d starts", err, starts.Load())
	}

	outcome <- fmt.Errorf("%w: the held start fails", ErrDocument)
	if _, err := Read(t.Context(), data, Request{}); err != nil && !errors.Is(err, ErrDocument) {
		t.Fatalf("the read after a failed start: %v", err)
	}
	read, err := Read(t.Context(), data, Request{})
	if err != nil || !strings.Contains(read.Text, "7f3e9c21") || starts.Load() != 2 {
		t.Fatalf("a read with a fresh context after a failed start: %q %v after %d starts", read.Text, err, starts.Load())
	}
}
