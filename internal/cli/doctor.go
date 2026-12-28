package cli

import (
	"bufio"
	"bytes"
	"embed"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/kyago/pylon/internal/config"
	"github.com/kyago/pylon/internal/fsutil"
	"github.com/kyago/pylon/internal/layout"
	"github.com/spf13/cobra"
)

// Check represents a single dependency check.
// Spec Reference: Section 7 "pylon doctor"
type Check struct {
	Name        string
	Required    bool
	Verify      func() (version string, err error)
	InstallURL  string
	BrewFormula string // Homebrew formula name; empty when brew install is not documented
}

var baseChecks = []Check{
	{
		Name:       "git",
		Required:   true,
		Verify:     verifyGit,
		InstallURL: "https://git-scm.com/downloads",
	},
	{
		Name:       "gh",
		Required:   true,
		Verify:     verifyGH,
		InstallURL: "https://cli.github.com/",
	},
}

func newDoctorCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "필수 도구 확인과 워크스페이스 생성 파일 갱신",
		Long: `필수 도구가 설치되어 있는지 확인하고 워크스페이스의 생성 파일을 갱신합니다.
파일 변경 없이 루트와 현재 프로젝트만 확인하려면 pylon status를 사용하세요.

pylon 소유인 .pylon/builtin/(커맨드, 매뉴얼)도 이 바이너리에 담긴
버전으로 되돌립니다. .pylon/agents/, .pylon/skills/, .pylon/commands/의 사용자 리소스는 건드리지
않으며, 이름이 같으면 내장 리소스가 우선합니다.

--fix-excludes는 .pylon/ 제외 항목이 없는 프로젝트의 .git/info/exclude에
.pylon/을 추가합니다.

이전 릴리스가 만들었고 이제 읽지 않는 파일(.pylon/runtime/, .pylon/history/,
*.pylon-bak, 프로젝트의 .pylon/verify.yml)은 목록으로 보여 주며,
--prune-legacy가 삭제합니다.`,
		RunE: runDoctor,
	}

	cmd.Flags().Bool("fix-excludes", false, "프로젝트 저장소에 빠진 .pylon/ exclude 항목을 자동으로 추가")
	cmd.Flags().Bool("yes", false, "확인 프롬프트(커맨드 동기화)를 건너뛰고 비인터랙티브로 실행")
	cmd.Flags().Bool("prune-legacy", false, "이전 버전이 남긴 파일(.pylon/runtime·history, *.pylon-bak, 프로젝트 verify.yml) 삭제")

	return cmd
}

// runChecks executes all doctor checks and returns results.
func runChecks(checks []Check) (allPassed bool, failures []Check) {
	allPassed = true
	for _, check := range checks {
		ver, err := check.Verify()
		reqLabel := ""
		if check.Required {
			reqLabel = " [필수]"
		}
		if err != nil {
			allPassed = false
			failures = append(failures, check)
			fmt.Printf("\u2717 %-10s %-10s%s\n", check.Name, "없음", reqLabel)
		} else {
			fmt.Printf("\u2713 %-10s %-10s%s\n", check.Name, ver, reqLabel)
		}
	}
	return allPassed, failures
}

func runDoctor(cmd *cobra.Command, args []string) error {
	fmt.Println("Pylon Doctor")
	fmt.Println(strings.Repeat("\u2500", 40))

	allPassed, failures := runChecks(currentDoctorChecks())

	// Sync the embedded resources and the files generated from them if in a workspace.
	fmt.Println()
	autoYes, _ := cmd.Flags().GetBool("yes")
	if err := syncGeneratedFilesIfWorkspace(cmd.InOrStdin(), autoYes); err != nil {
		return err
	}

	// Check project repo .pylon/ exclude settings (skip if git is missing)
	fixExcludes, _ := cmd.Flags().GetBool("fix-excludes")
	hasGit := true
	for _, f := range failures {
		if f.Name == "git" {
			hasGit = false
			break
		}
	}
	if hasGit {
		if !checkRepoExcludes(fixExcludes) {
			allPassed = false
		}
	} else {
		fmt.Println()
		fmt.Println("⚠ git 미설치로 프로젝트 exclude 검사 건너뜀")
	}

	if root, err := resolveRoot(); err == nil {
		if projects, err := config.DiscoverProjects(root); err == nil {
			hintUnscaffoldedProjects(root, projects)
			pruneLegacy, _ := cmd.Flags().GetBool("prune-legacy")
			reportLegacy(root, projects, pruneLegacy)
		}
	}

	fmt.Println()
	if allPassed {
		fmt.Println("모든 검사를 통과했습니다.")
		return nil
	}

	// 도구 미설치가 아닌 실패(예: exclude 누락)는 위에서 이미 경고로 안내됐다.
	if len(failures) > 0 {
		printInstallHints(failures)
	}
	return fmt.Errorf("doctor 검사 실패")
}

// installHint returns the install guidance for a failed check.
// When the tool has a brew formula and brew is available, the brew
// command is shown first with the download URL as fallback.
func installHint(c Check, hasBrew bool) string {
	if c.BrewFormula != "" && hasBrew {
		return fmt.Sprintf("brew install %s (또는 %s)", c.BrewFormula, c.InstallURL)
	}
	return c.InstallURL
}

// printInstallHints prints install guidance for each failed check.
func printInstallHints(failures []Check) {
	_, err := exec.LookPath("brew")
	hasBrew := err == nil
	fmt.Println("일부 검사가 실패했습니다. 없는 도구를 설치하세요:")
	for _, f := range failures {
		fmt.Printf("  %s: %s\n", f.Name, installHint(f, hasBrew))
	}
}

// checkRepoExcludes verifies that all projects have .pylon/
// in their .git/info/exclude for local-scope ignore.
// When fix is true, missing entries are automatically added.
// Returns true if all projects are OK, false if any are missing.
func checkRepoExcludes(fix bool) bool {
	root, err := resolveRoot()
	if err != nil {
		return true // not in a workspace, nothing to check
	}

	projects, err := config.DiscoverProjects(root)
	if err != nil || len(projects) == 0 {
		return true
	}

	// Filter to git-only projects and check exclude entries
	var gitProjects []config.ProjectInfo
	var missing []config.ProjectInfo
	for _, p := range projects {
		isGit, hasEntry := checkExcludeStatus(p.Path)
		if !isGit {
			continue // skip non-git directories
		}
		gitProjects = append(gitProjects, p)
		if !hasEntry {
			missing = append(missing, p)
		}
	}

	if len(gitProjects) == 0 {
		return true
	}

	fmt.Println()
	if len(missing) == 0 {
		fmt.Printf("✓ 모든 프로젝트에 .pylon/ exclude 설정됨 (%d개 프로젝트)\n", len(gitProjects))
		return true
	}

	if fix {
		fixed := 0
		for _, p := range missing {
			if err := excludePylonFromRepo(p.Path); err != nil {
				fmt.Printf("⚠ %s: exclude 설정 실패: %v\n", p.Name, err)
			} else {
				fmt.Printf("✓ %s: .pylon/ exclude 추가됨\n", p.Name)
				fixed++
			}
		}
		if fixed == len(missing) {
			fmt.Printf("✓ %d개 프로젝트 exclude 수정 완료\n", fixed)
			return true
		}
		fmt.Printf("⚠ %d/%d 프로젝트 exclude 수정 완료, %d개 실패\n", fixed, len(missing), len(missing)-fixed)
		return false
	}

	fmt.Printf("⚠ .pylon/ exclude 미설정 프로젝트 %d개:\n", len(missing))
	for _, p := range missing {
		fmt.Printf("  - %s\n", p.Name)
	}
	fmt.Println("  수정: pylon doctor --fix-excludes 또는 각 프로젝트의 .git/info/exclude에 '.pylon/' 추가")
	return false
}

// hintUnscaffoldedProjects points out workspace-root git repos that have no
// .pylon/ at all (e.g. a fresh clone) — doctor cannot regenerate verify.yml
// for them because project discovery requires .pylon/ to exist.
func hintUnscaffoldedProjects(root string, projects []config.ProjectInfo) {
	known := make(map[string]bool, len(projects))
	for _, p := range projects {
		known[p.Name] = true
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || strings.HasPrefix(name, ".") || known[name] {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, name, ".git")); err != nil {
			continue
		}
		if config.IsWorkspaceWorktree(root, filepath.Join(root, name)) {
			continue
		}
		fmt.Printf("ℹ %s: .pylon/ 미초기화 git 프로젝트 — pylon add-project %s --skip-clone 으로 초기화하세요\n", name, name)
	}
}

// checkExcludeStatus returns whether a project is a git repo and whether
// its .git/info/exclude contains .pylon/.
func checkExcludeStatus(projectDir string) (isGitRepo bool, hasEntry bool) {
	excludePath, err := resolveGitExcludePath(projectDir)
	if err != nil {
		return false, false // not a git repo
	}

	data, err := os.ReadFile(excludePath)
	if err != nil {
		return true, false // git repo but no exclude file
	}

	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == ".pylon/" {
			return true, true
		}
	}
	return true, false
}

// RunDoctorChecks runs doctor checks with detailed output and returns whether all passed.
// Used internally by pylon init.
func RunDoctorChecks() (bool, error) {
	fmt.Println("Pylon Doctor")
	fmt.Println(strings.Repeat("\u2500", 40))

	allPassed, failures := runChecks(currentDoctorChecks())

	fmt.Println()
	if !allPassed {
		printInstallHints(failures)
	}

	return allPassed, nil
}

func currentDoctorChecks() []Check {
	return baseChecks
}

func verifyGit() (string, error) {
	out, err := exec.Command("git", "--version").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git을 찾을 수 없습니다: %w", err)
	}
	// "git version 2.44.0"
	ver := strings.TrimSpace(string(out))
	ver = strings.TrimPrefix(ver, "git version ")
	return ver, nil
}

func verifyGH() (string, error) {
	out, err := exec.Command("gh", "--version").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("gh를 찾을 수 없습니다: %w", err)
	}
	// "gh version 2.65.0 (2024-...)"
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) == 0 {
		return "", fmt.Errorf("gh 버전 출력이 비어 있습니다")
	}
	parts := strings.Fields(lines[0])
	if len(parts) >= 3 {
		return parts[2], nil
	}
	return lines[0], nil
}

// reconcileRootAgentFiles refreshes the CLAUDE.md marker and the pylon block in
// AGENTS.md, so `pylon doctor` recovers a workspace whose root files drifted. Returns
// whether AGENTS.md was written and the names of any root files backed up first.
func reconcileRootAgentFiles(root string) (bool, []string, error) {
	projects, err := config.DiscoverProjects(root)
	if err != nil {
		projects = nil // 탐색 실패 시 프로젝트 목록 없이라도 블록을 최신화한다
	}
	return ensureRootAgentFiles(root, projects)
}

// refreshProjectList updates the project list in AGENTS.md after add-project or
// delete-project. The project change is already done by then, so a failure only warns.
func refreshProjectList(root string) {
	_, backedUp, err := reconcileRootAgentFiles(root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "⚠ AGENTS.md 프로젝트 목록 갱신 실패: %v\n", err)
		return
	}
	for _, name := range backedUp {
		fmt.Fprintf(os.Stderr, "ℹ 기존 내용을 %s에 백업했습니다.\n", name)
	}
}

func syncGeneratedFilesIfWorkspace(in io.Reader, autoYes bool) error {
	root, err := resolveRoot()
	if err != nil {
		return nil // not in a workspace, skip
	}

	// A malformed opt-in must not change the manual or remove existing skills.
	if _, err := config.LoadSettings(root); err != nil {
		return err
	}

	// Validate the managed block before any other workspace changes.
	updated, backedUp, err := reconcileRootAgentFiles(root)
	for _, name := range backedUp {
		fmt.Printf("ℹ 기존 내용을 %s에 백업했습니다.\n", name)
	}
	if err != nil {
		return fmt.Errorf("루트 에이전트 파일 갱신 실패: %w", err)
	}
	if updated {
		fmt.Println("✓ AGENTS.md의 pylon 블록을 갱신했습니다")
	}

	wrote, err := syncWorkspaceResources(root)
	if err != nil {
		return fmt.Errorf("내장 리소스 동기화 실패: %w", err)
	}
	if wrote {
		fmt.Println("✓ 내장 리소스 갱신 (.pylon/builtin/)")
	} else {
		fmt.Println("✓ 내장 리소스 최신 상태")
	}
	if err := ensureGitignore(root); err != nil {
		return fmt.Errorf(".gitignore 갱신 실패: %w", err)
	}

	if err := syncClaudeAgentLinks(root); err != nil {
		return fmt.Errorf(".claude/agents/ 심링크 갱신 실패: %w", err)
	}
	if err := syncClaudeSkillLinks(root); err != nil {
		return fmt.Errorf(".claude/skills/ 심링크 갱신 실패: %w", err)
	}

	if removed, err := removePylonHooks(layout.ClaudeDir(root)); err != nil {
		return fmt.Errorf(".claude/settings.json 훅 제거 실패: %w", err)
	} else if removed {
		fmt.Println("✓ .claude/settings.json에서 pylon 훅 제거")
	}
	pruneLegacyHookMemory(root)

	return syncClaudeCommandsIfWorkspace(in, autoYes)
}

// builtinFile is one embedded resource, addressed by its slash path under
// .pylon/builtin/ (e.g. "agents/architect.md").
type builtinFile struct {
	rel     string
	content []byte
}

// embeddedBuiltinFiles lists every embedded resource in a stable order.
func embeddedBuiltinFiles() ([]builtinFile, error) {
	sets := []struct {
		fs  embed.FS
		dir string
	}{
		{embeddedCommands, "commands"},
		{embeddedReference, "reference"},
	}
	var files []builtinFile
	for _, set := range sets {
		entries, err := set.fs.ReadDir(set.dir)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			rel := set.dir + "/" + entry.Name()
			content, err := set.fs.ReadFile(rel)
			if err != nil {
				return nil, err
			}
			files = append(files, builtinFile{rel: rel, content: content})
		}
	}
	return files, nil
}

// init only installs the core resources and never prunes a pre-existing .agents directory.
func syncBuiltinResources(root string) (bool, error) {
	return syncBuiltinFiles(root, false)
}

func syncWorkspaceResources(root string) (bool, error) {
	settings, err := config.LoadSettings(root)
	if err != nil {
		return false, err
	}
	changed, err := syncBuiltinFiles(root, settings.CodexSkills)
	if err != nil {
		return changed, err
	}
	if err := syncCodexSkills(root, settings.CodexSkills); err != nil {
		return changed, fmt.Errorf("워크스페이스 Codex 스킬 동기화 실패: %w", err)
	}
	return changed, nil
}

// syncBuiltinFiles keeps .pylon/builtin/ identical to the embedded resources and
// returns whether anything under it changed.
//
// Ownership contract: .pylon/builtin/ belongs to pylon. Every run compares each file
// with the embeds, rewrites the missing or differing ones and deletes files the embeds
// no longer have — so a dropped built-in disappears with no migration step and a
// damaged builtin heals on the next doctor. Nothing is removed wholesale, so
// concurrent runs converge instead of racing. User files in .pylon/<kind>/ are never
// touched; readers take the built-in first, so a same-named user file is ignored.
// Shared by init, doctor and `pylon mem inject` so they can never drift.
func syncBuiltinFiles(root string, codexSkills bool) (bool, error) {
	files, err := embeddedBuiltinFiles()
	if err != nil {
		return false, fmt.Errorf("내장 리소스 읽기 실패: %w", err)
	}

	if codexSkills {
		skills, err := codexBuiltinFiles(root)
		if err != nil {
			return false, err
		}
		files = append(files, skills...)
	}
	builtinDir := layout.BuiltinDir(root)
	changed := false
	want := make(map[string]bool, len(files))
	for _, f := range files {
		want[f.rel] = true
	}
	// Prune before writing. On case-insensitive volumes a stale OPENAI.YAML
	// resolves as openai.yaml, but WalkDir reports the original spelling.
	// 내장 파일이 더는 없는 디렉터리(예: 에이전트를 내장하던 때의 agents/)만 지운다.
	// 파일이 들어갈 디렉터리는 비어 있어도 두어야 동시 실행의 쓰기가 실패하지 않는다.
	wantDirs := map[string]bool{".": true}
	for rel := range want {
		for d := path.Dir(rel); d != "."; d = path.Dir(d) {
			wantDirs[d] = true
		}
	}
	var staleDirs []string
	err = filepath.WalkDir(builtinDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil // 동시 실행이 먼저 지웠다
			}
			return err
		}
		rel, err := filepath.Rel(builtinDir, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if !wantDirs[filepath.ToSlash(rel)] {
				staleDirs = append(staleDirs, p)
			}
			return nil
		}
		if wantDirs[filepath.ToSlash(rel)] {
			return fmt.Errorf("내장 디렉터리 경로에 다른 파일이 있습니다: %s", p)
		}
		// A concurrent sync may be staging a replacement in this directory.
		if wantDirs[filepath.ToSlash(filepath.Dir(rel))] && strings.HasPrefix(d.Name(), fsutil.AtomicTempPrefix) {
			return nil
		}
		if want[filepath.ToSlash(rel)] {
			return nil
		}
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
		changed = true
		return nil
	})
	if err != nil {
		return changed, fmt.Errorf(".pylon/builtin 정리 실패: %w", err)
	}
	for i := len(staleDirs) - 1; i >= 0; i-- { // 하위부터. 비어 있을 때만 지워진다
		if os.Remove(staleDirs[i]) == nil {
			changed = true
		}
	}

	for _, f := range files {
		target := filepath.Join(builtinDir, filepath.FromSlash(f.rel))
		perm := os.FileMode(0644)
		if strings.HasSuffix(f.rel, ".sh") {
			perm = 0755
		}
		if info, err := os.Lstat(target); err == nil && info.Mode().IsRegular() && info.Mode().Perm() == perm {
			if data, err := os.ReadFile(target); err == nil && bytes.Equal(data, f.content) {
				continue
			}
		}
		// Replace shared inodes without touching their content or mode.
		// Staging beside the target keeps rename on the same filesystem.
		if err := fsutil.WriteFileAtomic(target, f.content, perm); err != nil {
			return changed, fmt.Errorf(".pylon/builtin/%s 쓰기 실패: %w", f.rel, err)
		}
		changed = true
	}
	return changed, nil
}

// commandDiff describes how the on-disk .claude/commands/ differs from the
// desired command set.
type commandDiff struct {
	added   []string // in desired, missing on disk
	changed []string // present but content differs
	removed []string // previously managed files no longer desired, deleted on apply
}

func (d commandDiff) empty() bool {
	return len(d.added) == 0 && len(d.changed) == 0 && len(d.removed) == 0
}

// diffClaudeCommands compares the desired command set against the on-disk
// .claude/commands/. Removals are limited to previously managed files, mirroring
// applyClaudeCommands — user-added commands are never flagged for deletion.
func diffClaudeCommands(commandsDir string, desired map[string]string) commandDiff {
	var d commandDiff
	for rel, content := range desired {
		existing, err := os.ReadFile(filepath.Join(commandsDir, rel))
		if err != nil {
			d.added = append(d.added, rel)
		} else if !bytes.Equal(existing, []byte(content)) {
			d.changed = append(d.changed, rel)
		}
	}
	for rel := range readManagedClaudeCommandSet(commandsDir) {
		if _, ok := desired[rel]; ok {
			continue
		}
		if _, err := os.Stat(filepath.Join(commandsDir, rel)); err == nil {
			d.removed = append(d.removed, rel)
		}
	}
	sort.Strings(d.added)
	sort.Strings(d.changed)
	sort.Strings(d.removed)
	return d
}

// syncClaudeCommandsIfWorkspace reconciles .claude/commands/ with the desired
// command set when inside a pylon workspace. It prints a diff and only applies
// changes after the user consents (default: No). When autoYes is true the prompt
// is skipped and changes are applied automatically.
func syncClaudeCommandsIfWorkspace(in io.Reader, autoYes bool) error {
	root, err := resolveRoot()
	if err != nil {
		return nil // not in a workspace, skip
	}

	commandsDir := layout.ClaudeCommandsDir(root)
	desired := buildDesiredClaudeCommands(root)
	diff := diffClaudeCommands(commandsDir, desired)

	fmt.Println()
	if diff.empty() {
		fmt.Println("✓ Claude Code 커맨드 최신 상태")
		return nil
	}

	fmt.Println("🔄 Claude Code 커맨드 변경 사항:")
	for _, f := range diff.added {
		fmt.Printf("  + %s (추가)\n", f)
	}
	for _, f := range diff.changed {
		fmt.Printf("  ~ %s (변경)\n", f)
	}
	for _, f := range diff.removed {
		fmt.Printf("  - %s (삭제)\n", f)
	}

	if !autoYes {
		fmt.Print("적용하시겠습니까? [y/N]: ")
		answer, _ := bufio.NewReader(in).ReadString('\n')
		answer = strings.ToLower(strings.TrimSpace(answer))
		if answer != "y" && answer != "yes" {
			fmt.Println("커맨드 동기화 건너뜀")
			return nil
		}
	}

	if err := applyClaudeCommands(commandsDir, desired); err != nil {
		return fmt.Errorf("커맨드 동기화 실패: %w", err)
	}
	total := len(diff.added) + len(diff.changed) + len(diff.removed)
	fmt.Printf("✓ 커맨드 %d개 동기화 완료\n", total)
	return nil
}
