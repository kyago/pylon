package cli

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/kyago/pylon/internal/config"
	"github.com/kyago/pylon/internal/layout"
)

func newUninstallCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "워크스페이스에서 pylon을 완전히 제거",
		Long: `현재 워크스페이스 루트에서만 pylon을 완전히 제거합니다.

제거 대상:
  1. 생성 파일 (.claude/, CLAUDE.md, AGENTS.md)
  2. 프로젝트의 .pylon/ 디렉터리
  3. 워크스페이스 .pylon/ 디렉터리 (설정, 도메인 지식, 에이전트, 스킬, 메모리)
  4. .gitignore의 pylon 항목

프로젝트 소스 코드는 기본적으로 남깁니다.

--remove-projects는 clone한 프로젝트 디렉터리도 지웁니다.
--remove-binary는 $GOPATH/bin의 pylon 바이너리도 지웁니다.`,
		RunE: runUninstall,
	}

	cmd.Flags().BoolP("force", "f", false, "확인 프롬프트 생략")
	cmd.Flags().Bool("dry-run", false, "지우지 않고 제거 대상만 표시")
	cmd.Flags().Bool("remove-projects", false, "clone한 프로젝트 디렉터리도 제거")
	cmd.Flags().Bool("remove-binary", false, "$GOPATH/bin의 pylon 바이너리도 제거")

	return cmd
}

// uninstallPlan holds the list of actions to perform during uninstall.
type uninstallPlan struct {
	codexSkills       []string
	runtimeFiles      []string // .claude/, CLAUDE.md, AGENTS.md
	agentsStripPath   string   // AGENTS.md with user content — strip the pylon block only
	agentsSkippedPath string   // malformed AGENTS.md — preserve and report as skipped
	projectPylons     []string // {project}/.pylon/ directories
	cloneProjects     []string // standalone clone projects (only if --remove-projects)
	workspacePylon    string   // .pylon/ directory
	gitignorePath     string   // .gitignore to clean
	binaryPath        string   // pylon binary path (only if --remove-binary)
}

func runUninstall(cmd *cobra.Command, args []string) error {
	force, _ := cmd.Flags().GetBool("force")
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	removeProjects, _ := cmd.Flags().GetBool("remove-projects")
	removeBinary, _ := cmd.Flags().GetBool("remove-binary")

	// Never promote a child directory to a removal target, even with --force.
	target, err := workspaceTarget()
	if err != nil {
		return err
	}
	root, err := requireWorkspaceRoot(target)
	if err != nil {
		return err
	}

	if root != target {
		return fmt.Errorf("하위 경로에서는 제거할 수 없습니다. 워크스페이스 루트(%s)에서 실행하거나 --workspace로 루트를 지정하세요", root)
	}

	// Build uninstall plan
	plan, err := buildUninstallPlan(root, removeProjects, removeBinary)
	if err != nil {
		return fmt.Errorf("제거 계획 작성 실패: %w", err)
	}

	// Show plan
	printUninstallPlan(plan)

	if dryRun {
		fmt.Println("\n(dry-run: 변경한 것이 없습니다)")
		return nil
	}

	// Confirm
	if !force {
		fmt.Print("\n계속할까요? (y/N): ")
		reader := bufio.NewReader(os.Stdin)
		answer, _ := reader.ReadString('\n')
		answer = strings.TrimSpace(strings.ToLower(answer))
		if answer != "y" && answer != "yes" {
			fmt.Println("제거를 취소했습니다.")
			return nil
		}
	}

	// Execute uninstall
	return executeUninstall(root, plan)
}

func buildUninstallPlan(root string, removeProjects, removeBinary bool) (*uninstallPlan, error) {
	plan := &uninstallPlan{}

	// 1. Runtime artifacts
	claudeDir := layout.ClaudeDir(root)
	if dirExists(claudeDir) {
		plan.runtimeFiles = append(plan.runtimeFiles, claudeDir)
	}
	// Remove only the deterministic pointer. A hand-written CLAUDE.md is user-owned and
	// must survive uninstall.
	if f := layout.RootClaudePath(root); fileExists(f) {
		if data, err := os.ReadFile(f); err == nil && isPylonClaudeMD(data) {
			plan.runtimeFiles = append(plan.runtimeFiles, f)
		}
	}
	// AGENTS.md: pylon이 소유한 건 블록뿐이다. 블록 밖에 사용자 내용이 있으면 블록만
	// 벗겨내고, 블록뿐이면 파일째 지운다. 블록이 없는 파일은 손대지 않는다.
	agentsPath := layout.RootAgentsPath(root)
	if data, err := os.ReadFile(agentsPath); err == nil {
		s, e, blockState := findAgentsBlock(data)
		switch blockState {
		case agentsBlockComplete:
			rest := append(append([]byte{}, data[:s]...), data[e:]...)
			if len(bytes.TrimSpace(rest)) == 0 {
				plan.runtimeFiles = append(plan.runtimeFiles, agentsPath)
			} else {
				plan.agentsStripPath = agentsPath
			}
		case agentsBlockMalformed:
			// 마크다운 파일 하나 때문에 uninstall 전체를 막지 않는다 — 이 파일만 남기고 계속.
			plan.agentsSkippedPath = agentsPath
		}
	}
	// Codex는 내장 스킬 링크와 구버전이 생성한 SKILL.md만 제거한다.
	plan.codexSkills = managedCodexSkills(root)

	// 2. Discover projects and their .pylon/ directories
	projects, err := config.DiscoverProjects(root)
	if err != nil {
		return nil, fmt.Errorf("프로젝트 탐색 실패: %w", err)
	}
	for _, p := range projects {
		projectPylon := layout.PylonDir(p.Path)
		if dirExists(projectPylon) {
			plan.projectPylons = append(plan.projectPylons, projectPylon)
		}
		if removeProjects {
			plan.cloneProjects = append(plan.cloneProjects, p.Name)
		}
	}
	// 워크트리는 프로젝트가 아니므로 디렉터리는 두고 pylon 마커만 지운다.
	worktrees, err := config.DiscoverWorktrees(root)
	if err != nil {
		return nil, fmt.Errorf("워크트리 탐색 실패: %w", err)
	}
	for _, w := range worktrees {
		if dir := layout.PylonDir(w.Path); dirExists(dir) {
			plan.projectPylons = append(plan.projectPylons, dir)
		}
	}

	// 3. Workspace .pylon/
	pylonDir := layout.PylonDir(root)
	if dirExists(pylonDir) {
		plan.workspacePylon = pylonDir
	}

	// 4. .gitignore
	gitignorePath := filepath.Join(root, ".gitignore")
	if fileExists(gitignorePath) {
		plan.gitignorePath = gitignorePath
	}

	// 5. Binary
	if removeBinary {
		binaryPath, err := findPylonBinary()
		if err == nil && binaryPath != "" {
			plan.binaryPath = binaryPath
		}
	}

	return plan, nil
}

func printUninstallPlan(plan *uninstallPlan) {
	fmt.Println("다음 항목을 제거합니다:")
	fmt.Println()

	if len(plan.codexSkills) > 0 || len(plan.runtimeFiles) > 0 || plan.agentsStripPath != "" {
		fmt.Println("  [생성 파일]")
		for _, f := range slices.Concat(plan.runtimeFiles, plan.codexSkills) {
			fmt.Printf("    - %s\n", f)
		}
		if plan.agentsStripPath != "" {
			fmt.Printf("    - %s (pylon 블록만 제거, 사용자 내용 유지)\n", plan.agentsStripPath)
		}
	}

	if len(plan.projectPylons) > 0 {
		fmt.Println("  [프로젝트 .pylon/ 디렉터리]")
		for _, p := range plan.projectPylons {
			fmt.Printf("    - %s\n", p)
		}
	}

	if len(plan.cloneProjects) > 0 {
		fmt.Println("  [clone한 프로젝트 디렉터리]")
		for _, c := range plan.cloneProjects {
			fmt.Printf("    - %s/\n", c)
		}
	}

	if plan.workspacePylon != "" {
		fmt.Println("  [워크스페이스]")
		fmt.Printf("    - %s\n", plan.workspacePylon)
	}

	if plan.gitignorePath != "" {
		fmt.Println("  [.gitignore 정리]")
		fmt.Printf("    - %s (pylon 항목 제거)\n", plan.gitignorePath)
	}

	if plan.binaryPath != "" {
		fmt.Println("  [바이너리]")
		fmt.Printf("    - %s\n", plan.binaryPath)
	}

	if plan.agentsSkippedPath != "" {
		fmt.Printf("\n  ⚠ %v — 이 파일은 그대로 두고 나머지를 계속 제거합니다\n",
			agentsBlockMalformedError(plan.agentsSkippedPath))
	}
}

func executeUninstall(root string, plan *uninstallPlan) error {
	var errors []string
	agentsPath := layout.RootAgentsPath(root)
	claudePath := layout.RootClaudePath(root)
	shouldReconcileAgents := plan.agentsStripPath != "" || plan.agentsSkippedPath != ""

	// Recheck ownership after confirmation; never recursively remove a skill directory.
	for _, path := range managedCodexSkills(root) {
		if slices.Contains(plan.codexSkills, path) {
			if err := removeCodexSkill(path); err != nil {
				errors = append(errors, fmt.Sprintf("Codex 스킬 제거 실패 (%s): %v", path, err))
			}
		}
	}
	// Step 1: Remove runtime artifacts
	for _, f := range plan.runtimeFiles {
		if f == agentsPath {
			shouldReconcileAgents = true
			continue
		}
		if f == claudePath {
			data, err := os.ReadFile(f)
			if err != nil {
				if !os.IsNotExist(err) {
					errors = append(errors, fmt.Sprintf("CLAUDE.md 재확인 실패 (%s): %v", f, err))
				}
				continue
			}
			if !isPylonClaudeMD(data) {
				continue
			}
			if err := os.Remove(f); err != nil {
				errors = append(errors, fmt.Sprintf("생성 파일 제거 실패 (%s): %v", f, err))
			} else {
				fmt.Printf("✓ 제거: %s\n", f)
			}
			continue
		}
		if err := os.RemoveAll(f); err != nil {
			errors = append(errors, fmt.Sprintf("생성 파일 제거 실패 (%s): %v", f, err))
		} else {
			fmt.Printf("✓ 제거: %s\n", f)
		}
	}

	// Step 1.5: Re-read AGENTS.md immediately before changing it. The file may
	// have changed while the confirmation prompt was open, so the plan's earlier
	// delete/strip decision is not safe to execute blindly.
	if shouldReconcileAgents {
		skipped, err := executeAgentsUninstall(agentsPath)
		if err != nil {
			errors = append(errors, fmt.Sprintf("AGENTS.md 정리 실패 (%s): %v", agentsPath, err))
		}
		if skipped {
			plan.agentsSkippedPath = agentsPath
		} else {
			plan.agentsSkippedPath = ""
		}
	}

	// Step 2: Remove project-level .pylon/ directories
	for _, p := range plan.projectPylons {
		if err := os.RemoveAll(p); err != nil {
			errors = append(errors, fmt.Sprintf("프로젝트 .pylon/ 제거 실패 (%s): %v", p, err))
		} else {
			fmt.Printf("✓ 제거: %s\n", p)
		}
	}

	// Step 3: Remove clone project directories (if requested)
	if len(plan.cloneProjects) > 0 {
		for _, name := range plan.cloneProjects {
			projDir := filepath.Join(root, name)
			if err := os.RemoveAll(projDir); err != nil {
				errors = append(errors, fmt.Sprintf("clone한 프로젝트 제거 실패 (%s): %v", name, err))
			} else {
				fmt.Printf("✓ clone한 프로젝트 제거: %s\n", name)
			}
		}
	}

	// Step 4: Remove workspace .pylon/
	if plan.workspacePylon != "" {
		if err := os.RemoveAll(plan.workspacePylon); err != nil {
			errors = append(errors, fmt.Sprintf("워크스페이스 .pylon/ 제거 실패: %v", err))
		} else {
			fmt.Printf("✓ 제거: %s\n", plan.workspacePylon)
		}
	}

	// Step 5: Clean .gitignore
	if plan.gitignorePath != "" {
		if err := cleanGitignoreFull(plan.gitignorePath); err != nil {
			errors = append(errors, fmt.Sprintf(".gitignore 정리 실패: %v", err))
		} else {
			fmt.Printf("✓ .gitignore 정리\n")
		}
	}

	// Step 6: Remove binary
	if plan.binaryPath != "" {
		if err := os.Remove(plan.binaryPath); err != nil {
			errors = append(errors, fmt.Sprintf("바이너리 제거 실패 (%s): %v", plan.binaryPath, err))
		} else {
			fmt.Printf("✓ 바이너리 제거: %s\n", plan.binaryPath)
		}
	}

	fmt.Println()
	if len(errors) > 0 {
		fmt.Println("일부 항목을 제거하지 못했습니다:")
		for _, e := range errors {
			fmt.Printf("  ⚠ %s\n", e)
		}
		return fmt.Errorf("%d개 항목을 제거하지 못했습니다", len(errors))
	}

	if plan.agentsSkippedPath != "" {
		fmt.Printf("Pylon 제거를 완료했습니다. 단, malformed 관리 블록이 있는 %s는 그대로 남겼습니다.\n",
			plan.agentsSkippedPath)
		return nil
	}
	fmt.Println("Pylon을 완전히 제거했습니다.")
	return nil
}

// executeAgentsUninstall classifies the current file contents at execution time.
// It removes a pylon-only file, strips a complete block from user content,
// preserves a user-owned file without a block, and skips malformed blocks safely.
func executeAgentsUninstall(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	s, e, state := findAgentsBlock(data)
	switch state {
	case agentsBlockComplete:
		rest := append(append([]byte{}, data[:s]...), data[e:]...)
		if len(bytes.TrimSpace(rest)) == 0 {
			if err := os.Remove(path); err != nil {
				return false, err
			}
			fmt.Printf("✓ 제거: %s\n", path)
			return false, nil
		}
		if err := writeAgentsFile(path, rest); err != nil {
			return false, err
		}
		fmt.Printf("✓ pylon 블록 제거: %s\n", path)
		return false, nil
	case agentsBlockMalformed:
		return true, nil
	default:
		return false, nil
	}
}

// cleanGitignoreFull removes all pylon-related entries from .gitignore,
// including both workspace and Claude Code generated entries.
func cleanGitignoreFull(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	perm := info.Mode().Perm()

	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	lines := strings.Split(string(data), "\n")
	var cleaned []string
	pylonSection := false

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		// Detect pylon section markers (both workspace and generated)
		if trimmed == "# pylon" || trimmed == "# Pylon" ||
			trimmed == "# Pylon runtime (agent communication, state)" ||
			trimmed == "# Pylon-generated Claude Code config (dynamically generated)" ||
			// addClaudeDirToGitignore가 쓰는 헤더 — init의 헤더와 문구가 다르다.
			trimmed == "# Pylon-generated (dynamically generated)" ||
			trimmed == "# Pylon built-in resources (regenerated)" ||
			trimmed == "# Claude CLI agent symlinks (managed by pylon)" ||
			trimmed == "# Pylon root agent files (regenerated)" ||
			// 이전 릴리스의 init이 쓴 헤더 — 기존 워크스페이스 정리를 위해 계속 인식한다.
			trimmed == "# Pylon root agent files (regenerated; AI-authored)" {
			pylonSection = true
			continue
		}

		if pylonSection {
			// Skip pylon-specific entries
			if trimmed == "" {
				pylonSection = false
				continue
			}
			if strings.HasPrefix(trimmed, ".pylon/") ||
				strings.HasPrefix(trimmed, ".claude/") ||
				trimmed == "CLAUDE.md" || trimmed == "AGENTS.md" {
				continue
			}
			// Non-pylon entry ends the section
			pylonSection = false
		}

		cleaned = append(cleaned, line)
	}

	// Remove trailing empty lines that may result from section removal
	for len(cleaned) > 0 && strings.TrimSpace(cleaned[len(cleaned)-1]) == "" {
		cleaned = cleaned[:len(cleaned)-1]
	}
	if len(cleaned) > 0 {
		cleaned = append(cleaned, "") // ensure final newline
	}

	return os.WriteFile(path, []byte(strings.Join(cleaned, "\n")), perm)
}

// findPylonBinary locates the pylon binary in $GOPATH/bin.
func findPylonBinary() (string, error) {
	// Try GOPATH/bin first
	goPathCmd := exec.Command("go", "env", "GOPATH")
	output, err := goPathCmd.Output()
	if err == nil {
		goPath := strings.TrimSpace(string(output))
		if goPath != "" {
			binaryPath := filepath.Join(goPath, "bin", "pylon")
			if fileExists(binaryPath) {
				return binaryPath, nil
			}
		}
	}

	// Fallback: check if pylon is in PATH
	path, err := exec.LookPath("pylon")
	if err != nil {
		return "", fmt.Errorf("pylon 바이너리를 찾을 수 없습니다")
	}
	fmt.Printf("  경고: pylon 바이너리가 %s에 있습니다 ($GOPATH/bin이 아니며 시스템 설치일 수 있습니다)\n", path)
	return path, nil
}
