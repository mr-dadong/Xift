package l2search

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/mr-dadong/Xift/internal/fsatomic"
)

const rootsFileName = "roots.json"

type rootsFile struct {
	Roots []string `json:"roots"`
}

// LoadRoots reads the persisted L2 whitelist from the index directory.
func LoadRoots(dir string) ([]string, error) {
	raw, err := fsatomic.ReadFileStable(filepath.Join(dir, rootsFileName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("l2search: read roots: %w", err)
	}
	var rf rootsFile
	if err := json.Unmarshal(raw, &rf); err != nil {
		return nil, fmt.Errorf("l2search: parse roots: %w", err)
	}
	return rf.Roots, nil
}

// SaveRoots atomically persists the L2 whitelist in the index directory.
func SaveRoots(dir string, roots []string) error {
	raw, err := json.MarshalIndent(rootsFile{Roots: roots}, "", "  ")
	if err != nil {
		return err
	}
	if err := fsatomic.WriteFile(filepath.Join(dir, rootsFileName), raw, 0o644); err != nil {
		return fmt.Errorf("l2search: write roots: %w", err)
	}
	return nil
}
