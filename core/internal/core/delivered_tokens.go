package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

const deliveredTokensFile = "delivered-tokens.json"

const maxDeliveredTokens = 256

type deliveredTokenList struct {
	Version int      `json:"version"`
	Paths   []string `json:"paths"`
}

func RecordDeliveredTokens(directory string, paths ...string) (err error) {
	list := deliveredTokens(directory)
	for _, path := range paths {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return fmt.Errorf("%w: a delivered token file needs an absolute, clean path", ErrInvalid)
		}
		if !slices.Contains(list, path) {
			list = append(list, path)
		}
	}
	if len(list) > maxDeliveredTokens {
		return fmt.Errorf("%w: more than %d delivered token files", ErrInvalid, maxDeliveredTokens)
	}
	slices.Sort(list)
	data, err := json.Marshal(deliveredTokenList{Version: 1, Paths: list})
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(directory, ".delivered-tokens-")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer func() {
		if removeErr := os.Remove(temporary); !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}()
	_, writeErr := file.Write(append(data, '\n'))
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(temporary, filepath.Join(directory, deliveredTokensFile)); err != nil {
		return err
	}
	folder, err := os.Open(directory)
	if err != nil {
		return err
	}
	return errors.Join(folder.Sync(), folder.Close())
}

func deliveredTokens(directory string) []string {
	data, err := os.ReadFile(filepath.Join(directory, deliveredTokensFile))
	if err != nil {
		return nil
	}
	var list deliveredTokenList
	if json.Unmarshal(data, &list) != nil || list.Version != 1 {
		return nil
	}
	return list.Paths
}
