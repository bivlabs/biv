package present

import (
	"encoding/json"
	"path"
	"strconv"
	"strings"

	"github.com/bivlabs/biv/core/protocol"
)

var videoFailures = map[string]phrase{
	"unsupported_format": videoUnsupported,
	"damaged":            videoDamaged,
	"protected":          videoProtected,
	"no_video":           videoNoPicture,
	"outside_clip":       videoOutside,
	"too_slow":           videoTooSlow,
	"reader_failed":      videoReaderFailed,
	"reader_missing":     videoReaderMissing,
}

func videoFailure(output string) (phrase, bool) {
	for kind, k := range videoFailures {
		if strings.Contains(output, "look_at_video "+kind+":") {
			return k, true
		}
	}
	return 0, false
}

func videoDone(words *phrases, w protocol.Display, d *protocol.ItemDetail) protocol.Display {
	var result struct {
		Moments []json.RawMessage `json:"moments"`
	}
	if json.Unmarshal([]byte(d.Output), &result) != nil || len(result.Moments) == 0 {
		w.Done = w.Title
		return w
	}
	k, file := videoLooked, ""
	if len(result.Moments) == 1 {
		k = videoLookedOne
	}
	if len(d.Paths) > 0 {
		file = clipCells(path.Base(d.Paths[0]), 24)
	}
	w.Done = strings.NewReplacer("#1", strconv.Itoa(len(result.Moments)), "#2", file).Replace(words[k].Done)
	return w
}
