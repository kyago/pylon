// Package config locates the workspace root and its projects.
package config

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// ProjectInfo holds basic information about a discovered project.
type ProjectInfo struct {
	Name string
	Path string
}

// ErrNoWorkspace indicates that the entire ancestor search succeeded without a marker.
var ErrNoWorkspace = errors.New(".pylon/config.yml을 찾지 못했습니다")

// FindWorkspaceRoot walks up from startDir looking for a .pylon/ directory
// that contains a config.yml file (indicating a workspace root, not a sub-project).
// Sub-project .pylon/ directories may exist without config.yml, so the search
// continues upward until a proper workspace root is found.
// Returns the workspace root path or an error if not found.
func FindWorkspaceRoot(startDir string) (string, error) {
	dir, err := filepath.Abs(startDir)
	if err != nil {
		return "", fmt.Errorf("경로 확인 실패: %w", err)
	}

	for {
		pylonDir := filepath.Join(dir, ".pylon")
		info, err := os.Stat(pylonDir)
		if err != nil && !os.IsNotExist(err) {
			return "", fmt.Errorf("%s 확인 실패: %w", pylonDir, err)
		}
		if err == nil && info.IsDir() {
			configPath := filepath.Join(pylonDir, "config.yml")
			configInfo, err := os.Stat(configPath)
			if err != nil && !os.IsNotExist(err) {
				return "", fmt.Errorf("%s 확인 실패: %w", configPath, err)
			}
			if err == nil {
				if configInfo.Mode().IsRegular() {
					return dir, nil
				}
				return "", fmt.Errorf("잘못된 워크스페이스 설정: %s이(가) 있지만 일반 파일이 아닙니다", configPath)
			}
		}

		// Follow the physical parent when leaving a symlinked child. Keep
		// the caller's spelling when the link itself is a workspace root.
		if entry, err := os.Lstat(dir); err == nil && entry.Mode()&os.ModeSymlink != 0 {
			dir, err = filepath.EvalSymlinks(dir)
			if err != nil {
				return "", err
			}
		} else if err != nil && !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			// Reached filesystem root
			return "", fmt.Errorf("%w (%s에서 파일시스템 루트까지 탐색)", ErrNoWorkspace, startDir)
		}
		dir = parent
	}
}

// DiscoverProjects scans the workspace root for project directories.
// A project is identified as a subdirectory containing its own .pylon/ directory
// or being added as a standalone git clone in the workspace. Worktrees of a checkout
// in this workspace are not projects (see IsWorkspaceWorktree).
// Spec Reference: Section 4 "Workspace Structure"
func DiscoverProjects(root string) ([]ProjectInfo, error) {
	return scanPylonDirs(root, false)
}

// DiscoverWorktrees returns the subdirectories with a .pylon/ directory that
// DiscoverProjects leaves out as workspace worktrees.
func DiscoverWorktrees(root string) ([]ProjectInfo, error) {
	return scanPylonDirs(root, true)
}

func scanPylonDirs(root string, worktrees bool) ([]ProjectInfo, error) {
	var projects []ProjectInfo

	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("워크스페이스 루트 읽기 실패: %w", err)
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		name := entry.Name()
		// Skip hidden directories and common non-project directories
		if strings.HasPrefix(name, ".") {
			continue
		}

		projectDir := filepath.Join(root, name)
		if IsWorkspaceWorktree(root, projectDir) != worktrees {
			continue
		}

		// Check if directory has its own .pylon/ (project-level config)
		projectPylonDir := filepath.Join(projectDir, ".pylon")
		if _, err := os.Stat(projectPylonDir); err == nil {
			projects = append(projects, ProjectInfo{
				Name: name,
				Path: projectDir,
			})
		}
	}

	return projects, nil
}

// IsWorkspaceWorktree reports whether dir is a linked git worktree whose main checkout
// is the workspace root or a non-hidden direct subdirectory, per the discovery contract
// in AGENTS.md. Anything uncertain reports false, so a real project never disappears.
// shortcut: a worktree whose main repository moved has no git dir to inspect and reports
// false, fix it with `git worktree repair`.
func IsWorkspaceWorktree(root, dir string) bool {
	// Resolved first: git follows symlinks, while filepath.Join cleans ".." textually.
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	data, err := os.ReadFile(filepath.Join(realDir, ".git"))
	if err != nil {
		return false
	}
	gitDir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
	if !ok {
		return false
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(realDir, gitDir)
	}
	// Only linked worktrees have commondir; a submodule's git dir does not.
	data, err = os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return false
	}
	commonDir := strings.TrimSpace(string(data))
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(gitDir, commonDir)
	}
	commonDir, err = filepath.EvalSymlinks(commonDir)
	if err != nil || filepath.Base(commonDir) != ".git" {
		return false
	}
	// Ask git for the main checkout: a bare repository errors, core.worktree may place it
	// elsewhere. The caller's GIT_* and global config must not change the verdict.
	mainDir := filepath.Dir(commonDir)
	cmd := exec.Command("git", "--git-dir", commonDir, "rev-parse", "--show-toplevel")
	cmd.Dir = mainDir
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(env string) bool {
		return strings.HasPrefix(env, "GIT_")
	}), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.Output()
	if err != nil || !sameDir(strings.TrimSuffix(string(out), "\n"), mainDir) {
		return false
	}
	// os.SameFile: path spelling differs in case and normalization on APFS.
	if sameDir(mainDir, root) {
		return true
	}
	return !strings.HasPrefix(filepath.Base(mainDir), ".") && sameDir(filepath.Dir(mainDir), root)
}

func sameDir(a, b string) bool {
	aInfo, err := os.Stat(a)
	if err != nil {
		return false
	}
	bInfo, err := os.Stat(b)
	return err == nil && os.SameFile(aInfo, bInfo)
}
