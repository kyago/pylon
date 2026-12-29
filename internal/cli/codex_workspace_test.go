package cli

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/kyago/pylon/internal/layout"
)

// 이전 릴리스가 만든 포인터 스킬(마커 보유)만 지우고 사용자 스킬은 건드리지 않는다.
func TestPruneCodexSkills_RemovesOnlyGenerated(t *testing.T) {
	root := t.TempDir()
	skills := layout.CodexSkillsDir(root)
	write := func(name, body string) {
		t.Helper()
		dir := filepath.Join(skills, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("pl-pipeline", "---\nname: pl-pipeline\n---\n"+codexSkillMarker+"\n")
	write("deploy", "---\nname: deploy\n---\n"+codexSkillMarker+"\n")
	write("my-skill", "---\nname: my-skill\n---\nmine\n"+codexSkillMarker+"\n")

	if err := syncCodexSkills(root, false); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(filepath.Join(skills, "pl-pipeline")); !os.IsNotExist(err) {
		t.Errorf("generated skill survived: %v", err)
	}
	if _, err := os.Stat(filepath.Join(skills, "deploy")); !os.IsNotExist(err) {
		t.Errorf("legacy deploy survived: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(skills, "my-skill", "SKILL.md"))
	if err != nil || !strings.Contains(string(got), "mine") {
		t.Errorf("user skill touched: %q, %v", got, err)
	}
}

func TestCodexSkillsOptIn(t *testing.T) {
	root := newTestWorkspace(t)
	dir := layout.CodexSkillsDir(root)
	syncSkills := func(enabled bool) {
		t.Helper()
		data := "codex_skills: " + strconv.FormatBool(enabled) + "\n"
		if err := os.WriteFile(filepath.Join(layout.PylonDir(root), "config.yml"), []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
		if err := syncGeneratedFilesIfWorkspace(strings.NewReader(""), true); err != nil {
			t.Fatal(err)
		}
	}
	syncSkills(false)
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatal("default created .agents/skills")
	}
	syncSkills(true)
	syncSkills(true)
	for _, name := range []string{"pl-cleanup", "pl-add-project", "pl-project-list"} {
		path := filepath.Join(dir, name)
		data, err := os.ReadFile(filepath.Join(path, "SKILL.md"))
		if err != nil || !strings.HasPrefix(string(data), "---\nname: "+name+"\ndescription:") {
			t.Fatalf("%s: %v", name, err)
		}
		policy, err := os.ReadFile(filepath.Join(path, "agents", "openai.yaml"))
		if err != nil || string(policy) != "policy:\n  allow_implicit_invocation: false\n" {
			t.Fatalf("policy: %q %v", policy, err)
		}
	}
	link := filepath.Join(dir, "pl-cleanup")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("mine", link); err != nil {
		t.Fatal(err)
	}
	syncSkills(true)
	syncSkills(false)
	if got, err := os.Readlink(link); err != nil || got != "mine" {
		t.Fatalf("user link: %s, %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "pl-add-project")); !os.IsNotExist(err) {
		t.Fatal("disabled link survived")
	}
}

func TestCodexSharedSkillsUntouched(t *testing.T) {
	for _, parent := range []bool{false, true} {
		root := t.TempDir()
		dir := layout.CodexSkillsDir(root)
		link := dir
		if parent {
			link = filepath.Dir(dir)
		}
		if err := os.MkdirAll(filepath.Dir(link), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), link); err != nil {
			t.Fatal(err)
		}
		old := filepath.Join(dir, "pl-old", "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(old), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(old, []byte("---\nname: deploy\n---\n"+codexSkillMarker+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := syncCodexSkills(root, true); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(old); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(filepath.Join(dir, "pl-cleanup")); !os.IsNotExist(err) {
			t.Fatal("wrote through shared directory")
		}
		if len(managedCodexSkills(root)) != 0 {
			t.Fatal("shared skills planned for uninstall")
		}
	}
}

func TestCodexUninstallRechecksAndPreservesUserAssets(t *testing.T) {
	root := newTestWorkspace(t)
	dir := layout.CodexSkillsDir(root)
	if err := syncCodexSkills(root, true); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(dir, "deploy")
	if err := os.MkdirAll(legacy, 0755); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(legacy, "SKILL.md")
	if err := os.WriteFile(old, []byte("---\nname: deploy\n---\n"+codexSkillMarker+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	plan, err := buildUninstallPlan(root, false, false)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "pl-cleanup")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("mine", link); err != nil {
		t.Fatal(err)
	}
	asset := filepath.Join(legacy, "notes.md")
	if err := os.WriteFile(asset, []byte("mine"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := executeUninstall(root, plan); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(link); err != nil || got != "mine" {
		t.Fatalf("user link: %s, %v", got, err)
	}
	if _, err := os.Stat(asset); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{old, filepath.Join(dir, "pl-add-project")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("not removed: %s", path)
		}
	}
}

func TestCodexRejectsRedirectedBuiltin(t *testing.T) {
	root := newTestWorkspace(t)
	outside := t.TempDir()
	if err := os.MkdirAll(layout.BuiltinDir(root), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, layout.BuiltinResourceDir(root, "codex")); err != nil {
		t.Fatal(err)
	}
	if _, err := syncBuiltinFiles(root, true); err == nil {
		t.Fatal("accepted symlinked builtin")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) > 0 {
		t.Fatalf("external writes: %v %v", entries, err)
	}
}

func TestCodexInvalidSettingLeavesWorkspaceUntouched(t *testing.T) {
	root := newTestWorkspace(t)
	if err := os.WriteFile(filepath.Join(layout.PylonDir(root), "config.yml"), []byte("codex_skills: maybe\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := syncGeneratedFilesIfWorkspace(strings.NewReader(""), true); err == nil {
		t.Fatal("accepted invalid setting")
	}
	for _, path := range []string{layout.RootAgentsPath(root), layout.RootClaudePath(root), layout.CodexSkillsDir(root), layout.BuiltinDir(root)} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("unexpected change to %s", path)
		}
	}
}

func TestCodexBuiltinHardlink(t *testing.T) {
	root := newTestWorkspace(t)
	if _, err := syncBuiltinFiles(root, true); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(layout.BuiltinResourceDir(root, "codex"), "pl-cleanup")
	for _, rel := range []string{"SKILL.md", filepath.Join("agents", "openai.yaml")} {
		t.Run(rel, func(t *testing.T) {
			target := filepath.Join(dir, rel)
			original, err := os.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}
			user := filepath.Join(root, "user-"+filepath.Base(rel))
			data := original
			if rel == "SKILL.md" {
				data = []byte("user content")
			}
			if err := os.WriteFile(user, data, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(target); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(user, target); err != nil {
				t.Fatal(err)
			}
			if _, err := syncBuiltinFiles(root, true); err != nil {
				t.Fatal(err)
			}
			for path, want := range map[string][]byte{user: data, target: original} {
				if got, err := os.ReadFile(path); err != nil || string(got) != string(want) {
					t.Errorf("wrong contents: %s, %v", path, err)
				}
			}
			if info, err := os.Stat(user); err != nil || info.Mode().Perm() != 0600 {
				t.Error("user permissions changed")
			}
			if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0644 {
				t.Error("target permissions not repaired")
			}
		})
	}
}

func TestCodexPolicyCaseDrift(t *testing.T) {
	root := newTestWorkspace(t)
	if _, err := syncBuiltinFiles(root, true); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(layout.BuiltinResourceDir(root, "codex"), "pl-cleanup", "agents")
	policy := filepath.Join(dir, "openai.yaml")
	if err := os.Rename(policy, filepath.Join(dir, "OPENAI.YAML")); err != nil {
		t.Fatal(err)
	}
	if _, err := syncBuiltinFiles(root, true); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(policy); err != nil || string(got) != "policy:\n  allow_implicit_invocation: false\n" {
		t.Fatalf("policy missing: %v", err)
	}
	if changed, err := syncBuiltinFiles(root, true); err != nil || changed {
		t.Fatalf("not stable: %v, %v", changed, err)
	}
}

func TestProjectChangesRejectInvalidCodexSetting(t *testing.T) {
	root := newTestWorkspace(t)
	cfg := filepath.Join(layout.PylonDir(root), "config.yml")
	if err := os.WriteFile(cfg, []byte("auto_review: true\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ensureRootAgentFiles(root, nil); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(layout.RootAgentsPath(root))
	if err != nil || !strings.Contains(string(before), "## PR 자체 리뷰") {
		t.Fatal("missing review section")
	}
	if err := os.WriteFile(cfg, []byte("auto_review: true\ncodex_skills: maybe\n"), 0644); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(root, "service")
	if err := os.Mkdir(child, 0755); err != nil {
		t.Fatal(err)
	}
	cmd := newAddProjectCmd()
	cmd.SetArgs([]string{"service", "--skip-clone"})
	if err := cmd.Execute(); err == nil {
		t.Error("unexpected add")
	}
	if _, err := os.Stat(layout.PylonDir(child)); !os.IsNotExist(err) {
		t.Error("created project files")
	}
	if err := os.MkdirAll(layout.PylonDir(child), 0755); err != nil {
		t.Fatal(err)
	}
	if err := runDeleteProject("service", false, true); err == nil {
		t.Error("unexpected delete")
	}
	if _, err := os.Stat(layout.PylonDir(child)); err != nil {
		t.Fatal(err)
	}
	if after, err := os.ReadFile(layout.RootAgentsPath(root)); err != nil || string(before) != string(after) {
		t.Error("changed AGENTS.md")
	}
}
