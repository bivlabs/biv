package bivhome

import (
	"fmt"
	"os"
	"path/filepath"
)

func Root() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate the home folder: %w", err)
	}
	return filepath.Join(home, ".biv"), nil
}

func Core() (string, error) { return folder("core") }

func Settings() (string, error) { return folder("settings") }

func Drafts() (string, error) { return folder("drafts") }

func Skills() (string, error) { return folder("skills") }

func folder(name string) (string, error) {
	root, err := Root()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, name), nil
}
