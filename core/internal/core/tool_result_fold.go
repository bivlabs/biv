package core

import (
	"cmp"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/provider"
)

const (
	foldResultTokens = 25_000
	foldHeadBytes    = 16 << 10
	foldNoticeBytes  = 512
	foldFloorBytes   = 2 << 10
)

type ToolResultFold struct {
	Results []FoldedToolResult `json:"results"`
}

type FoldedToolResult struct {
	ToolCallID    string `json:"tool_call_id"`
	Tool          string `json:"tool"`
	OriginalBytes int    `json:"original_bytes"`
	KeptBytes     int    `json:"kept_bytes"`
}

type foldLimits struct {
	result, turn, head int
}

func toolFoldLimits(request Request, window int64, resultCap int) foldLimits {
	ceiling := cmp.Or(request.ContextBytes, 4<<20)
	limits := foldLimits{result: ceiling / 8, turn: ceiling / 2, head: min(foldHeadBytes, ceiling/8)}
	window = cmp.Or(request.ContextWindowTokens, window)
	if budget := window - int64(request.MaxTokens) - request.ContextMarginTokens; window > 0 && budget > 0 {
		limits.result = min(limits.result, int(min(foldResultTokens, budget/8))*bytesPerToken)
		limits.turn = min(limits.turn, int(budget/2)*bytesPerToken)
		limits.head = limits.result
	}
	if resultCap > 0 && limits.result > resultCap {
		limits.result, limits.head = resultCap, min(limits.head, resultCap)
	}
	limits.head = max(limits.head-foldNoticeBytes, 0)
	return limits
}

func foldToolResults(results []provider.Message, tools map[string]string, limits foldLimits) []FoldedToolResult {
	room := make([]int, len(results))
	for i, result := range results {
		room[i] = len(result.Content)
		if room[i] > limits.result {
			room[i] = limits.head + foldNoticeBytes
		}
	}
	if share := commonFoldSize(room, limits.turn); share >= 0 {
		for i := range room {
			room[i] = min(room[i], share)
		}
	}
	var folded []FoldedToolResult
	for i, result := range results {
		if room[i] >= len(result.Content) {
			continue
		}
		fold := FoldedToolResult{ToolCallID: result.ToolCallID, Tool: tools[result.ToolCallID],
			OriginalBytes: len(result.Content), KeptBytes: foldCut(result.Content, max(room[i]-foldNoticeBytes, 0))}
		if len(foldedContent(result.Content, fold)) < len(result.Content) {
			folded = append(folded, fold)
		}
	}
	return folded
}

func commonFoldSize(sizes []int, turn int) int {
	total, largest := 0, 0
	for _, size := range sizes {
		total, largest = total+size, max(largest, size)
	}
	if total <= turn {
		return -1
	}
	fits := func(share int) bool {
		sum := 0
		for _, size := range sizes {
			sum += min(size, share)
		}
		return sum <= turn
	}
	low, high := foldFloorBytes, largest
	if !fits(low) {
		return foldFloorBytes
	}
	for low < high {
		middle := (low + high + 1) / 2
		if fits(middle) {
			low = middle
		} else {
			high = middle - 1
		}
	}
	return low
}

func foldCut(content string, limit int) int {
	cut := min(limit, len(content))
	for i := 0; i < cut; {
		r, size := utf8.DecodeRuneInString(content[i:])
		if r == utf8.RuneError && size == 1 || i+size > cut {
			cut = i
			break
		}
		i += size
	}
	if line := strings.LastIndexByte(content[:cut], '\n'); line >= 0 {
		cut = line + 1
	}
	return cut
}

func foldedContent(content string, fold FoldedToolResult) string {
	tool := cmp.Or(fold.Tool, "tool")
	return content[:fold.KeptBytes] + fmt.Sprintf("\n\nNote: this %s result is %d bytes; the first %d are shown "+
		"above and %d are not shown. To read the rest, call %s again narrowed (read_file with offset_bytes and "+
		"limit_bytes, a narrower search, or a command that prints less) instead of repeating the same call.",
		tool, fold.OriginalBytes, fold.KeptBytes, fold.OriginalBytes-fold.KeptBytes, tool)
}

func applyToolFold(messages []provider.Message, fold ToolResultFold) {
	for _, folded := range fold.Results {
		for i := len(messages) - 1; i >= 0; i-- {
			if messages[i].Role != provider.ToolRole || messages[i].ToolCallID != folded.ToolCallID {
				continue
			}
			if len(messages[i].Content) == folded.OriginalBytes && folded.KeptBytes < folded.OriginalBytes {
				messages[i].Content = foldedContent(messages[i].Content, folded)
			}
			break
		}
	}
}

func foldTurnResults(j *journal, request Request, window int64, resultCap int, calls []provider.ToolCall, results []provider.Message) (*ToolResultFold, error) {
	tools := make(map[string]string, len(calls))
	for _, call := range calls {
		tools[call.ID] = call.Name
	}
	folded := foldToolResults(results, tools, toolFoldLimits(request, window, resultCap))
	if len(folded) == 0 {
		return nil, nil
	}
	fold := &ToolResultFold{Results: folded}
	if err := j.append(Event{Kind: "tool_results_folded", ToolFold: fold}); err != nil {
		return nil, err
	}
	return fold, nil
}
