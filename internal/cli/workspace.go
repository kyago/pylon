package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kyago/pylon/internal/config"
)

// workspaceTarget resolves symlinks before looking for ancestors. init can
// target a directory that does not yet exist, even below a symlink.
func workspaceTarget() (string, error) {
	dir, err := filepath.Abs(flagWorkspace)
	if err != nil {
		return "", err
	}
	var suffix string
	for {
		resolved, err := filepath.EvalSymlinks(dir)
		if err == nil {
			return filepath.Join(resolved, suffix), nil
		}
		if !os.IsNotExist(err) || filepath.Dir(dir) == dir {
			return "", err
		}
		suffix = filepath.Join(filepath.Base(dir), suffix)
		dir = filepath.Dir(dir)
	}
}

// resolveRoot finds the pylon workspace root, starting from the --workspace
// flag value (or the current directory when unset).
func resolveRoot() (string, error) {
	startDir := flagWorkspace
	if startDir == "" {
		startDir = "."
	}
	return requireWorkspaceRoot(startDir)
}

func requireWorkspaceRoot(startDir string) (string, error) {
	root, err := config.FindWorkspaceRoot(startDir)
	if errors.Is(err, config.ErrNoWorkspace) {
		return "", fmt.Errorf("pylon 워크스페이스가 아닙니다 — 'pylon init'을 먼저 실행하세요")
	}
	return root, err
}

// Project changes regenerate the managed instructions. Validate settings before
// changing the checkout so a bad key cannot silently disable auto_review.
func projectChangeRoot() (string, error) {
	root, err := resolveRoot()
	if err != nil {
		return "", err
	}
	if _, err := config.LoadSettings(root); err != nil {
		return "", err
	}
	return root, nil
}
