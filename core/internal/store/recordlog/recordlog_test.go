package recordlog

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func fixture(t *testing.T, contents string) *os.File {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "records")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	if _, err := file.WriteString(contents); err != nil {
		t.Fatal(err)
	}
	return file
}

func openFixture(t *testing.T, contents string) (*Log, *os.File) {
	t.Helper()
	file := fixture(t, contents)
	log, err := Open(file, nil)
	if err != nil {
		t.Fatal(err)
	}
	return log, file
}

func diskContents(t *testing.T, file *os.File) string {
	t.Helper()
	raw, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestOpenStreamsEveryCompleteRecord(t *testing.T) {
	large := `{"payload":"` + strings.Repeat("x", 2<<20) + `"}`
	records := []string{`{"sequence":1}`, "", strings.Repeat("a", 4095), large, " \r"}
	contents := strings.Join(records, "\n") + "\n"
	file := fixture(t, contents+"incomplete")
	var seen []string
	log, err := Open(file, func(sequence uint64, raw []byte) error {
		if sequence != uint64(len(seen)+1) {
			t.Fatalf("sequence = %d, want %d", sequence, len(seen)+1)
		}
		seen = append(seen, string(raw))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(seen, records) {
		t.Fatal("complete records changed or were skipped")
	}
	if log.Count() != uint64(len(records)) || len(log.ends) != len(records) {
		t.Fatalf("count = %d, offsets = %d", log.Count(), len(log.ends))
	}
	if got := diskContents(t, file); got != contents {
		t.Fatal("tail truncation changed committed bytes")
	}
	offset, err := file.Seek(0, io.SeekCurrent)
	if err != nil || offset != int64(len(contents)) {
		t.Fatalf("append offset = %d, %v", offset, err)
	}
	for i, want := range records {
		raw, err := log.Read(uint64(i + 1))
		if err != nil || string(raw) != want {
			t.Fatalf("record %d changed: error = %v", i+1, err)
		}
	}
}

func TestOpenTailAndEmptyFiles(t *testing.T) {
	for _, contents := range []string{"", "incomplete", "\n", "a\nb", "a\nb\n"} {
		t.Run(fmt.Sprintf("%q", contents), func(t *testing.T) {
			file := fixture(t, contents)
			calls := 0
			log, err := Open(file, func(uint64, []byte) error {
				calls++
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			count := strings.Count(contents, "\n")
			want := contents[:strings.LastIndex(contents, "\n")+1]
			if log.Count() != uint64(count) || calls != count {
				t.Fatalf("count = %d, callbacks = %d, want %d", log.Count(), calls, count)
			}
			if got := diskContents(t, file); got != want {
				t.Fatalf("disk = %q, want %q", got, want)
			}
			if err := log.Append([]byte("next")); err != nil {
				t.Fatal(err)
			}
			if got := diskContents(t, file); got != want+"next\n" {
				t.Fatalf("append after recovery = %q", got)
			}
		})
	}
}

func TestOpenVisitorErrorLeavesFileUntouchedAndBorrowed(t *testing.T) {
	const contents = "one\ninvalid\nthree\nincomplete"
	file := fixture(t, contents)
	rejected := errors.New("invalid typed record")
	var sequences []uint64
	log, err := Open(file, func(sequence uint64, raw []byte) error {
		sequences = append(sequences, sequence)
		if string(raw) == "invalid" {
			return rejected
		}
		return nil
	})
	if log != nil || !errors.Is(err, rejected) {
		t.Fatalf("Open = %v, %v", log, err)
	}
	if !reflect.DeepEqual(sequences, []uint64{1, 2}) {
		t.Fatalf("visits = %v", sequences)
	}
	if got := diskContents(t, file); got != contents {
		t.Fatalf("failed validation changed disk: %q", got)
	}
	if _, err := file.Stat(); err != nil {
		t.Fatalf("Open closed borrowed file: %v", err)
	}
}

func TestOpenFileErrors(t *testing.T) {
	t.Run("closed", func(t *testing.T) {
		file := fixture(t, "")
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		if log, err := Open(file, nil); log != nil || !errors.Is(err, os.ErrClosed) {
			t.Fatalf("Open = %v, %v", log, err)
		}
	})
	t.Run("read", func(t *testing.T) {
		file, err := os.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if log, err := Open(file, nil); log != nil || err == nil {
			t.Fatalf("Open directory = %v, %v", log, err)
		}
	})
	t.Run("truncate", func(t *testing.T) {
		source := fixture(t, "one\ntail")
		file, err := os.Open(source.Name())
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if log, err := Open(file, nil); log != nil || err == nil {
			t.Fatalf("Open read-only tail = %v, %v", log, err)
		}
		if got := diskContents(t, source); got != "one\ntail" {
			t.Fatalf("failed truncation changed disk: %q", got)
		}
	})
}

func TestAppendReadScanAndReopen(t *testing.T) {
	log, file := openFixture(t, "one\ntwo\n")
	backing := []byte("three sentinel")
	raw := backing[:5]
	before := append([]byte(nil), backing...)
	if err := log.Append(raw); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(backing, before) {
		t.Fatal("Append modified caller backing array")
	}
	if log.Count() != 3 {
		t.Fatalf("count = %d", log.Count())
	}
	originalOffset, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		t.Fatal(err)
	}
	read, err := log.Read(2)
	if err != nil || string(read) != "two" {
		t.Fatalf("Read = %q, %v", read, err)
	}
	read[0] = 'X'
	var seen []string
	if err := log.Scan(1, 3, func(sequence uint64, raw []byte) error {
		seen = append(seen, fmt.Sprintf("%d:%s", sequence, raw))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(seen, []string{"2:two", "3:three"}) {
		t.Fatalf("Scan = %v", seen)
	}
	batch, err := log.Batch(0, 3, 2, 20)
	if err != nil || len(batch) != 2 || string(batch[0]) != "one" || string(batch[1]) != "two" {
		t.Fatalf("Batch = %q, %v", batch, err)
	}
	batch[0][0] = 'X'
	offset, err := file.Seek(0, io.SeekCurrent)
	if err != nil || offset != originalOffset {
		t.Fatalf("reads moved writer offset: %d -> %d, %v", originalOffset, offset, err)
	}
	if err := log.Append([]byte("four")); err != nil {
		t.Fatal(err)
	}
	const want = "one\ntwo\nthree\nfour\n"
	if got := diskContents(t, file); got != want {
		t.Fatalf("disk = %q, want %q", got, want)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := os.OpenFile(file.Name(), os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	restored, err := Open(reopened, nil)
	if err != nil || restored.Count() != 4 {
		t.Fatalf("reopened log = %v, %v", restored, err)
	}
	for i, expected := range []string{"one", "two", "three", "four"} {
		raw, err := restored.Read(uint64(i + 1))
		if err != nil || string(raw) != expected {
			t.Fatalf("reopened record %d = %q, %v", i+1, raw, err)
		}
	}
}

func TestRangeValidationAndEmptyRanges(t *testing.T) {
	log, file := openFixture(t, "one\ntwo\n")
	for _, sequence := range []uint64{0, 3, ^uint64(0)} {
		if raw, err := log.Read(sequence); raw != nil || !errors.Is(err, ErrRange) {
			t.Fatalf("Read(%d) = %q, %v", sequence, raw, err)
		}
	}
	for _, bounds := range [][2]uint64{{1, 0}, {0, 3}, {3, 3}, {^uint64(0), ^uint64(0)}} {
		err := log.Scan(bounds[0], bounds[1], func(uint64, []byte) error {
			t.Fatal("invalid Scan visited")
			return nil
		})
		if !errors.Is(err, ErrRange) {
			t.Fatalf("Scan%v = %v", bounds, err)
		}
		if raw, err := log.Batch(bounds[0], bounds[1], 1, 1); raw != nil || !errors.Is(err, ErrRange) {
			t.Fatalf("Batch%v = %q, %v", bounds, raw, err)
		}
	}
	for _, targets := range [][2]int{{0, 1}, {1, 0}, {-1, 1}, {1, -1}} {
		if raw, err := log.Batch(0, 0, targets[0], targets[1]); raw != nil || !errors.Is(err, ErrRange) {
			t.Fatalf("Batch targets %v = %q, %v", targets, raw, err)
		}
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	for sequence := uint64(0); sequence <= 2; sequence++ {
		if err := log.Scan(sequence, sequence, nil); err != nil {
			t.Fatalf("empty Scan(%d) = %v", sequence, err)
		}
		if raw, err := log.Batch(sequence, sequence, 1, 1); raw != nil || err != nil {
			t.Fatalf("empty Batch(%d) = %q, %v", sequence, raw, err)
		}
	}
}

func TestScanStopsAtVisitorError(t *testing.T) {
	log, _ := openFixture(t, "one\ntwo\nthree\n")
	rejected := errors.New("stop visiting")
	var seen []uint64
	err := log.Scan(0, 3, func(sequence uint64, raw []byte) error {
		seen = append(seen, sequence)
		if sequence == 2 {
			return rejected
		}
		return nil
	})
	if !errors.Is(err, rejected) || !reflect.DeepEqual(seen, []uint64{1, 2}) {
		t.Fatalf("Scan = %v, visits %v", err, seen)
	}
}

func TestBatchTargets(t *testing.T) {
	log, _ := openFixture(t, "aa\nbbb\ncccc\nz\n")
	tests := []struct {
		name           string
		after, through uint64
		records, bytes int
		want           []string
	}{
		{name: "count", through: 4, records: 2, bytes: 100, want: []string{"aa", "bbb"}},
		{name: "exact bytes exclude delimiters", through: 4, records: 4, bytes: 5, want: []string{"aa", "bbb"}},
		{name: "next does not fit", through: 4, records: 4, bytes: 4, want: []string{"aa"}},
		{name: "oversized first", after: 2, through: 4, records: 4, bytes: 1, want: []string{"cccc"}},
		{name: "pinned head", through: 2, records: 4, bytes: 100, want: []string{"aa", "bbb"}},
		{name: "suffix", after: 3, through: 4, records: 4, bytes: 100, want: []string{"z"}},
		{name: "empty", after: 2, through: 2, records: 4, bytes: 100},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			batch, err := log.Batch(test.after, test.through, test.records, test.bytes)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, raw := range batch {
				got = append(got, string(raw))
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("Batch = %q, want %q", got, test.want)
			}
		})
	}
}

func TestBoundedReadsDoNotTouchExcludedRecords(t *testing.T) {
	log, file := openFixture(t, "aa\nbbb\ncccc\n")
	if err := file.Truncate(3); err != nil {
		t.Fatal(err)
	}
	for _, bounds := range [][4]int{{0, 3, 1, 100}, {0, 3, 3, 2}, {0, 1, 3, 100}} {
		raw, err := log.Batch(uint64(bounds[0]), uint64(bounds[1]), bounds[2], bounds[3])
		if err != nil || len(raw) != 1 || string(raw[0]) != "aa" {
			t.Fatalf("bounded Batch%v = %q, %v", bounds, raw, err)
		}
	}
	if err := log.Scan(0, 1, func(uint64, []byte) error { return nil }); err != nil {
		t.Fatalf("bounded Scan = %v", err)
	}
	if raw, err := log.Batch(0, 3, 3, 100); raw != nil || !errors.Is(err, io.EOF) {
		t.Fatalf("unreadable Batch = %q, %v", raw, err)
	}
	visits := 0
	err := log.Scan(0, 3, func(uint64, []byte) error {
		visits++
		return nil
	})
	if !errors.Is(err, io.EOF) || visits != 1 {
		t.Fatalf("unreadable Scan = %v, visits %d", err, visits)
	}
}

func TestReadRequiresCompleteIndexedRecord(t *testing.T) {
	log, file := openFixture(t, "one\n")
	if err := file.Truncate(3); err != nil {
		t.Fatal(err)
	}
	if raw, err := log.Read(1); raw != nil || !errors.Is(err, io.EOF) {
		t.Fatalf("missing delimiter Read = %q, %v", raw, err)
	}
}

func TestAppendWriteFailurePoisonsLogAndPreservesReads(t *testing.T) {
	source := fixture(t, "one\ntwo\n")
	file, err := os.Open(source.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	log, err := Open(file, nil)
	if err != nil {
		t.Fatal(err)
	}
	failure := log.Append([]byte("three"))
	if failure == nil || log.Count() != 2 {
		t.Fatalf("failed Append = %v, count %d", failure, log.Count())
	}
	if err := log.Append([]byte("four")); err != failure {
		t.Fatalf("poisoned Append = %v, want original %v", err, failure)
	}
	raw, err := log.Batch(0, 2, 2, 100)
	if err != nil || len(raw) != 2 || string(raw[0]) != "one" || string(raw[1]) != "two" {
		t.Fatalf("committed Batch after failure = %q, %v", raw, err)
	}
	if got := diskContents(t, source); got != "one\ntwo\n" {
		t.Fatalf("failed append changed committed file: %q", got)
	}
}

func TestAppendSyncFailureDoesNotPublish(t *testing.T) {
	file, err := os.OpenFile(os.DevNull, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	log, err := Open(file, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("probe\n")); err != nil {
		t.Fatalf("fixture Write = %v", err)
	}
	if err := file.Sync(); err == nil {
		t.Fatal("fixture unexpectedly supports Sync")
	}
	failure := log.Append([]byte("one"))
	if failure == nil || !strings.Contains(failure.Error(), "sync record") || log.Count() != 0 {
		t.Fatalf("Append = %v, count %d", failure, log.Count())
	}
	if err := log.Append([]byte("two")); err != failure {
		t.Fatalf("poisoned Append = %v, want %v", err, failure)
	}
	if raw, err := log.Read(1); raw != nil || !errors.Is(err, ErrRange) {
		t.Fatalf("unacknowledged Read = %q, %v", raw, err)
	}
}

func TestAppendClosedFileDoesNotPublish(t *testing.T) {
	log, file := openFixture(t, "one\n")
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := log.Append([]byte("two")); !errors.Is(err, os.ErrClosed) || log.Count() != 1 {
		t.Fatalf("Append closed file = %v, count %d", err, log.Count())
	}
}

func TestEmptyLogRanges(t *testing.T) {
	log, _ := openFixture(t, "")
	if log.Count() != 0 {
		t.Fatalf("count = %d", log.Count())
	}
	if err := log.Scan(0, 0, nil); err != nil {
		t.Fatal(err)
	}
	if raw, err := log.Batch(0, 0, 1, 1); raw != nil || err != nil {
		t.Fatalf("empty Batch = %q, %v", raw, err)
	}
	if raw, err := log.Read(1); raw != nil || !errors.Is(err, ErrRange) {
		t.Fatalf("empty Read = %q, %v", raw, err)
	}
}

func TestAppendLargeRecordIsReturnedWhole(t *testing.T) {
	log, file := openFixture(t, "")
	raw := []byte(`{"payload":"` + strings.Repeat("x", 2<<20) + `"}`)
	if err := log.Append(raw); err != nil {
		t.Fatal(err)
	}
	if err := log.Append([]byte("{}")); err != nil {
		t.Fatal(err)
	}
	batch, err := log.Batch(0, 2, 128, 1<<20)
	if err != nil || len(batch) != 1 || !bytes.Equal(batch[0], raw) {
		t.Fatalf("oversized Batch: count %d, error %v", len(batch), err)
	}
	if stat, err := file.Stat(); err != nil || stat.Size() != int64(len(raw)+4) {
		t.Fatalf("file size = %v, %v", stat, err)
	}
}

func TestReadResultsAreNotCached(t *testing.T) {
	log, file := openFixture(t, "one\n")
	raw, err := log.Read(1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt([]byte("two"), 0); err != nil {
		t.Fatal(err)
	}
	next, err := log.Read(1)
	if err != nil || string(next) != "two" || string(raw) != "one" {
		t.Fatalf("reads = %q, %q, %v", raw, next, err)
	}
}

func TestOpenNeverOwnsDescriptor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "records")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	log, err := Open(file, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Append([]byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("caller close = %v", err)
	}
	if _, err := log.Read(1); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("read after caller close = %v", err)
	}
}
