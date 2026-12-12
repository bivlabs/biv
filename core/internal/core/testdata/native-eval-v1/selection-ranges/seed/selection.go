package selection

import (
	"errors"
	"strconv"
	"strings"
)

var ErrSelection = errors.New("invalid selection")

func ParseSelection(text string) ([]int, error) {
	result := []int{}
	if strings.TrimSpace(text) == "" {
		return result, nil
	}
	seen := map[int]bool{}
	for _, item := range strings.Split(text, ",") {
		value, err := strconv.Atoi(strings.TrimSpace(item))
		if err != nil || value < 1 || value > 16 {
			return nil, ErrSelection
		}
		if !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	return result, nil
}
