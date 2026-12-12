package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"syscall"

	"github.com/bivlabs/biv/core/internal/documents"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/videolook"
)

func lookAtVideoDefinition() provider.Tool {
	return provider.Tool{Name: "look_at_video", Description: "Look at what happens in a workspace video (MOV, MP4 or M4V) and when. " +
		"Before you call it, tell the person in one short sentence that you are going to look at moments from the video. " +
		"It sees at most 18 moments, evenly spread over the video or over start_seconds to end_seconds, and attaches them as " +
		"up to 2 pictures of 9 moments each, 3 to a row, with each moment's time in its corner. The result lists the time " +
		"of every moment. Answer with those times (m:ss) so the person can jump to them, and say how far apart the moments " +
		"are; to look closer at part of the video, call it again with start_seconds and end_seconds.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"start_seconds":{"type":"number","minimum":0},"end_seconds":{"type":"number","exclusiveMinimum":0}},"required":["path"],"additionalProperties":false}`)}
}

type videoArguments struct {
	Path  string   `json:"path"`
	Start *float64 `json:"start_seconds"`
	End   *float64 `json:"end_seconds"`
}

var videoRefusals = map[videolook.Kind]string{
	videolook.UnsupportedFormat: "this computer cannot open this kind of video; MOV, MP4 and M4V can be read",
	videolook.Damaged:           "the video file is damaged or is not a video",
	videolook.Protected:         "the video is copy-protected",
	videolook.NoVideo:           "the file has sound but no picture",
	videolook.OutsideClip:       "start_seconds is past the end of the video",
	videolook.TooSlow:           "reading the video took longer than its limit",
	videolook.ReaderFailed:      "the video reader gave no usable answer",
	videolook.ReaderMissing:     "the part of Biv that reads videos is missing",
}

func lookAtVideo(e Executor, ctx context.Context, root *os.Root, call provider.ToolCall) (string, error) {
	var args videoArguments
	if err := decode(call.Arguments, &args); err != nil {
		return "", err
	}
	if args.Start != nil && *args.Start < 0 || args.End != nil && *args.End <= 0 {
		return "", fmt.Errorf("%w: start_seconds must be at least 0 and end_seconds above 0", ErrArguments)
	}
	if args.Start != nil && args.End != nil && *args.Start >= *args.End {
		return "", fmt.Errorf("%w: start_seconds must come before end_seconds", ErrArguments)
	}
	refused := func(kind videolook.Kind) error {
		return fmt.Errorf("look_at_video %s: %s", kind, videoRefusals[kind])
	}
	hint, ok := videolook.Type(args.Path)
	if !ok {
		return "", refused(videolook.UnsupportedFormat)
	}
	file, err := videoOpen(root, args.Path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	if e.VideoReader == nil {
		return "", refused(videolook.ReaderMissing)
	}
	look, err := e.VideoReader(ctx, videolook.Request{File: file, Type: hint, Start: args.Start, End: args.End})
	if err != nil {
		return "", err
	}
	if look.Kind != videolook.OK {
		return "", refused(look.Kind)
	}
	type moment struct {
		Picture int     `json:"picture"`
		Place   int     `json:"place"`
		At      string  `json:"at"`
		Seconds float64 `json:"seconds"`
	}
	result := struct {
		Path     string   `json:"path"`
		Duration string   `json:"duration"`
		Every    string   `json:"about_every"`
		Moments  []moment `json:"moments"`
		Attached string   `json:"attached,omitempty"`
	}{Path: args.Path, Duration: videoClock(look.Duration)}
	if len(look.Times) > 1 {
		result.Every = strconv.FormatFloat((look.Times[len(look.Times)-1]-look.Times[0])/float64(len(look.Times)-1), 'f', 1, 64) + " s"
	}
	for i, at := range look.Times {
		result.Moments = append(result.Moments, moment{Picture: i/videolook.PerSheet + 1, Place: i%videolook.PerSheet + 1, At: videoClock(at), Seconds: at})
	}
	pictures := make([]documents.Picture, len(look.Sheets))
	for i, sheet := range look.Sheets {
		pictures[i] = documents.Picture{Name: fmt.Sprintf("video-moments-%d.jpg", i+1), MediaType: "image/jpeg", Data: sheet}
	}
	if e.Pictures == nil {
		result.Attached = "The pictures cannot be attached here."
	} else if err := e.Pictures(call.ID, pictures); err != nil {
		return "", fmt.Errorf("attach pictures: %w", err)
	}
	data, err := json.Marshal(result)
	return string(data), err
}

func videoOpen(root *os.Root, path string) (*os.File, error) {
	info, err := root.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errNotRegular
	}
	f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if info, err = f.Stat(); err != nil || !info.Mode().IsRegular() {
		f.Close()
		if err == nil {
			err = errNotRegular
		}
		return nil, err
	}
	return f, nil
}

func videoClock(seconds float64) string {
	tenths := int(seconds * 10)
	if h := tenths / 36000; h > 0 {
		return fmt.Sprintf("%d:%02d:%02d.%d", h, tenths/600%60, tenths/10%60, tenths%10)
	}
	return fmt.Sprintf("%d:%02d.%d", tenths/600, tenths/10%60, tenths%10)
}
