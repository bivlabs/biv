package videolook

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func videoFake(t *testing.T, dir, body string) string {
	t.Helper()
	path := filepath.Join(dir, "biv-video")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func videoSheet(t *testing.T, width, height int) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := jpeg.Encode(&out, image.NewGray(image.Rect(0, 0, width, height)), nil); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func videoHugeSheet(t *testing.T) []byte {
	t.Helper()
	sheet := videoSheet(t, 8, 8)
	i := bytes.Index(sheet, []byte{0xff, 0xc0})
	if i < 0 || i+9 > len(sheet) {
		t.Fatal("no frame header")
	}
	copy(sheet[i+5:i+9], []byte{0xff, 0xff, 0xff, 0xff})
	return sheet
}

func videoReply(t *testing.T, kind Kind, duration float64, times []float64, sheets ...[]byte) []byte {
	t.Helper()
	w := map[string]any{"kind": kind, "duration": duration, "times": times}
	var encoded []string
	for _, s := range sheets {
		encoded = append(encoded, base64.StdEncoding.EncodeToString(s))
	}
	w["sheets"] = encoded
	data, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func videoTimes(n int) []float64 {
	times := make([]float64, n)
	for i := range times {
		times[i] = float64(i) + 0.5
	}
	return times
}

func videoClip(t *testing.T, dir string) (*os.File, []byte) {
	t.Helper()
	data := []byte("pretend this is a QuickTime movie")
	path := filepath.Join(dir, "clip.mov")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f, data
}

func TestVideoLookHandsTheOpenFileAndNoPath(t *testing.T) {
	dir := t.TempDir()
	file, data := videoClip(t, dir)
	sheet := videoSheet(t, 1920, 1080)
	reply := videoReply(t, OK, 12, videoTimes(10), sheet, videoSheet(t, 640, 360))
	if err := os.WriteFile(filepath.Join(dir, "reply"), reply, 0o600); err != nil {
		t.Fatal(err)
	}
	fake := videoFake(t, dir, "/bin/cat <&3 > '"+dir+"/seen'\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done > '"+dir+"/args'\n"+
		"printf '%s' \"${HOME-unset}\" > '"+dir+"/home'\n/bin/cat '"+dir+"/reply'\n")
	start, end := 1.5, 9.0
	r := Request{File: file, Type: "mov", Start: &start, End: &end}
	look, err := Run(fake)(t.Context(), r)
	if err != nil || look.Kind != OK || look.Duration != 12 || len(look.Times) != 10 || len(look.Sheets) != 2 || !bytes.Equal(look.Sheets[0], sheet) {
		t.Fatalf("look=%v times=%v sheets=%d err=%v", look.Kind, look.Times, len(look.Sheets), err)
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if read("seen") != string(data) {
		t.Fatal("the reader did not get the open file on descriptor 3")
	}
	args := strings.Fields(read("args"))
	want := []string{"--type", "mov", "--count", "18", "--start", "1.5", "--end", "9"}
	if !slices.Equal(args, want) || !slices.Equal(Arguments(r), want) {
		t.Fatalf("args=%q", args)
	}
	for _, a := range args {
		if strings.Contains(a, "/") || strings.Contains(a, "clip") {
			t.Fatalf("a path reached the reader: %q", a)
		}
	}
	if read("home") != "unset" {
		t.Fatal("the reader inherited the engine's environment")
	}
}

func videoHeldChild(t *testing.T, dir, block string) (string, <-chan error) {
	t.Helper()
	held, opened := filepath.Join(dir, "held"), filepath.Join(dir, "opened")
	for _, fifo := range []string{held, opened} {
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	eof := make(chan error, 1)
	go func() {
		f, err := os.Open(held)
		if err != nil {
			eof <- err
			return
		}
		defer f.Close()
		_, err = io.Copy(io.Discard, f)
		eof <- err
	}()
	return "( exec 9>'" + held + "' >/dev/null 2>&1; echo x > '" + opened + "'; read line < '" + block + "' ) &\nread x < '" + opened + "'\n", eof
}

func TestVideoLookEndsTheReadersGroupAtTheDeadline(t *testing.T) {
	dir := t.TempDir()
	file, _ := videoClip(t, dir)
	ready, block := filepath.Join(dir, "ready"), filepath.Join(dir, "block")
	for _, fifo := range []string{ready, block} {
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	child, eof := videoHeldChild(t, dir, block)
	fake := videoFake(t, dir, child+"printf '%s %s\\n' $$ \"$(/bin/ps -o pgid= -p $$)\" > '"+ready+"'\nread line < '"+block+"'\n")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	expire := make(chan struct{})
	type result struct {
		look Look
		err  error
	}
	done := make(chan result, 1)
	go func() {
		look, err := look(ctx, fake, expire, Request{File: file, Type: "mp4"})
		done <- result{look, err}
	}()
	started := make(chan string, 1)
	go func() {
		b, _ := os.ReadFile(ready)
		started <- string(b)
	}()
	var line string
	select {
	case line = <-started:
	case <-ctx.Done():
		t.Fatal("the reader never started")
	}
	if ids := strings.Fields(line); len(ids) != 2 || ids[0] != ids[1] {
		t.Fatalf("the reader is not the leader of its own process group: %q", line)
	}
	close(expire)
	select {
	case got := <-done:
		if got.err != nil || got.look.Kind != TooSlow {
			t.Fatalf("look=%v err=%v", got.look.Kind, got.err)
		}
	case <-ctx.Done():
		t.Fatal("the reader was not ended at its deadline")
	}
	select {
	case err := <-eof:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("a process the reader started outlived its deadline")
	}
}

func TestVideoLookEndsWhatTheReaderLeftBehind(t *testing.T) {
	dir := t.TempDir()
	file, _ := videoClip(t, dir)
	block := filepath.Join(dir, "block")
	if err := syscall.Mkfifo(block, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "reply"), videoReply(t, OK, 12, videoTimes(1), videoSheet(t, 64, 36)), 0o600); err != nil {
		t.Fatal(err)
	}
	child, eof := videoHeldChild(t, dir, block)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	look, err := Run(videoFake(t, dir, child+"/bin/cat '"+dir+"/reply'\n"))(ctx, Request{File: file, Type: "mov"})
	if err != nil || look.Kind != OK {
		t.Fatalf("look=%v err=%v", look.Kind, err)
	}
	select {
	case err := <-eof:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("a process the reader started outlived the reader")
	}
}

func TestVideoLookRefusesAnUntrustedReply(t *testing.T) {
	sheet := videoSheet(t, 640, 360)
	big := append(bytes.Clone(sheet), make([]byte, MaxSheetBytes)...)
	for name, reply := range map[string][]byte{
		"three_sheets":        videoReply(t, OK, 30, videoTimes(18), sheet, sheet, sheet),
		"sheet_too_wide":      videoReply(t, OK, 30, videoTimes(1), videoSheet(t, MaxSheetEdge+1, 10)),
		"sheet_header_huge":   videoReply(t, OK, 30, videoTimes(1), videoHugeSheet(t)),
		"sheet_too_large":     videoReply(t, OK, 30, videoTimes(1), big),
		"sheet_not_a_picture": videoReply(t, OK, 30, videoTimes(1), []byte("not a picture")),
		"nineteen_times":      videoReply(t, OK, 30, videoTimes(19), sheet, sheet),
		"times_not_rising":    videoReply(t, OK, 30, []float64{1, 1}, sheet),
		"time_after_the_clip": videoReply(t, OK, 3, []float64{1, 4}, sheet),
		"time_before_zero":    videoReply(t, OK, 3, []float64{-1, 2}, sheet),
		"no_duration":         videoReply(t, OK, 0, videoTimes(1), sheet),
		"sheets_do_not_match": videoReply(t, OK, 30, videoTimes(10), sheet),
		"no_times":            videoReply(t, OK, 30, nil),
		"unknown_kind":        []byte(`{"kind":"maybe"}`),
		"refusal_with_times":  []byte(`{"kind":"damaged","times":[1]}`),
		"unknown_field":       []byte(`{"kind":"damaged","path":"/x"}`),
		"two_objects":         []byte(`{"kind":"damaged"}{"kind":"damaged"}`),
		"not_json":            []byte("frames"),
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			file, _ := videoClip(t, dir)
			if err := os.WriteFile(filepath.Join(dir, "reply"), reply, 0o600); err != nil {
				t.Fatal(err)
			}
			look, err := Run(videoFake(t, dir, "/bin/cat '"+dir+"/reply'\n"))(t.Context(), Request{File: file, Type: "mov"})
			if err != nil || look.Kind != ReaderFailed || look.Sheets != nil {
				t.Fatalf("look=%v sheets=%d err=%v", look.Kind, len(look.Sheets), err)
			}
		})
	}
	for name, body := range map[string]string{
		"too_long":  "printf '%s' '{\"kind\":\"damaged\"}'\n/usr/bin/head -c " + strings.Repeat("9", 8) + " /dev/zero | /usr/bin/tr '\\0' ' '\n",
		"exit_code": "printf '%s' '{\"kind\":\"damaged\"}'\nexit 1\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			file, _ := videoClip(t, dir)
			look, err := Run(videoFake(t, dir, body))(t.Context(), Request{File: file, Type: "mov"})
			if err != nil || look.Kind != ReaderFailed {
				t.Fatalf("look=%v err=%v", look.Kind, err)
			}
		})
	}
}

func TestVideoReplySizesASheetBeforeDecodingIt(t *testing.T) {
	reply := videoReply(t, OK, 30, videoTimes(1), videoHugeSheet(t))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	look, err := decode(reply)
	runtime.ReadMemStats(&after)
	if err != nil || look.Kind != ReaderFailed {
		t.Fatalf("look=%v err=%v", look.Kind, err)
	}
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 64<<20 {
		t.Fatalf("refusing the sheet allocated %d bytes", grew)
	}
}

func TestVideoLookPassesEachRefusalKind(t *testing.T) {
	for _, kind := range []Kind{UnsupportedFormat, Damaged, Protected, NoVideo, OutsideClip} {
		dir := t.TempDir()
		file, _ := videoClip(t, dir)
		fake := videoFake(t, dir, "printf '%s\\n' '{\"kind\":\""+string(kind)+"\"}'\n")
		look, err := Run(fake)(t.Context(), Request{File: file, Type: "mov"})
		if err != nil || look.Kind != kind || look.Times != nil || look.Sheets != nil {
			t.Fatalf("%s: look=%+v err=%v", kind, look, err)
		}
	}
}

func TestVideoLookStartsNothingItShouldNot(t *testing.T) {
	dir := t.TempDir()
	file, _ := videoClip(t, dir)
	marker := filepath.Join(dir, "started")
	fake := videoFake(t, dir, ": > '"+marker+"'\n")
	if look, err := Run(fake)(t.Context(), Request{File: file, Type: "webm"}); err != nil || look.Kind != UnsupportedFormat {
		t.Fatalf("look=%v err=%v", look.Kind, err)
	}
	for _, program := range []string{filepath.Join(dir, "absent"), "biv-video", dir} {
		if look, err := Run(program)(t.Context(), Request{File: file, Type: "mov"}); err != nil || look.Kind != ReaderMissing {
			t.Fatalf("%s: look=%v err=%v", program, look.Kind, err)
		}
	}
	if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("a reader was started for a video it cannot read", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Run(fake)(ctx, Request{File: file, Type: "mov"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled look returned %v", err)
	}
}

func TestVideoReaderIsTheProgramBesideTheEngine(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		t.Fatal(err)
	}
	got, err := videoBesidePath()
	if err != nil || got != filepath.Join(filepath.Dir(self), "biv-video") || !filepath.IsAbs(got) {
		t.Fatalf("reader path %q, %v", got, err)
	}
	dir := t.TempDir()
	file, _ := videoClip(t, dir)
	if look, err := Beside()(t.Context(), Request{File: file, Type: "mov"}); err != nil || look.Kind != ReaderMissing {
		t.Fatalf("no program beside the test binary: %v %v", look.Kind, err)
	}
}

func TestVideoTypeComesFromTheFileNameAlone(t *testing.T) {
	for name, want := range map[string]string{"a/Clip.MOV": "mov", "b.mp4": "mp4", "c.m4v": "m4v"} {
		if got, ok := Type(name); !ok || got != want {
			t.Fatalf("%s: %q %t", name, got, ok)
		}
	}
	for _, name := range []string{"d.webm", "e.mkv", "f", "g.mov.txt", ".mov/h"} {
		if _, ok := Type(name); ok {
			t.Fatalf("%s accepted", name)
		}
	}
}
