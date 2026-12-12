package reminders

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

var ErrZone = errors.New("this computer's time zone is unknown")

func LocalZone() (string, error) {
	if name, ok := zoneName(os.Getenv("TZ")); ok {
		return name, nil
	}
	return linkedZone("/etc/localtime")
}

func linkedZone(path string) (string, error) {
	target, err := os.Readlink(path)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrZone, err)
	}
	name, ok := zoneName(target)
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrZone, target)
	}
	return name, nil
}

func zoneName(value string) (string, bool) {
	value = strings.TrimPrefix(value, ":")
	if _, after, found := strings.Cut(value, "zoneinfo/"); found {
		value = after
	}
	if value == "" || value == "Local" || strings.HasPrefix(value, "/") {
		return "", false
	}
	if _, err := time.LoadLocation(value); err != nil {
		return "", false
	}
	return value, true
}
