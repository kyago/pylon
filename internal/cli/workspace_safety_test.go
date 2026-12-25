package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kyago/pylon/internal/layout"
)

func TestChildCannotUninstallWorkspace(t *testing.T) {
	root := newTestWorkspace(t)
	child := filepath.Join(root, "app")
	if err := os.MkdirAll(layout.PylonDir(child), 0755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	childLink := filepath.Join(t.TempDir(), "child")
	if err := os.Symlink(child, childLink); err != nil {
		t.Fatal(err)
	}
	t.Chdir(child)
	for _, target := range []string{"", child, childLink} {
		flagWorkspace = target
		cmd := newUninstallCmd()
		cmd.SetArgs([]string{"--force", "--remove-projects"})
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "하위 경로") {
			t.Fatalf("target %q: %v", target, err)
		}
		for _, path := range []string{layout.PylonDir(child), layout.PylonDir(root)} {
			if _, err := os.Stat(path); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, target := range []string{root, alias} {
		flagWorkspace = target
		cmd := newUninstallCmd()
		cmd.SetArgs([]string{"--dry-run"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInitRejectsNestedWorkspace(t *testing.T) {
	root := newTestWorkspace(t)
	stubInitDoctorChecks(t, true)
	app := filepath.Join(root, "app")
	if err := os.MkdirAll(layout.PylonDir(app), 0755); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(root, "other")
	if err := os.Mkdir(other, 0755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(other, alias); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{app, other, filepath.Join(alias, "missing")} {
		flagWorkspace = target
		err := newInitCmd().Execute()
		if err == nil || !strings.Contains(err.Error(), "상위 워크스페이스") || strings.Contains(err.Error(), "uninstall") {
			t.Fatalf("target %q: %v", target, err)
		}
	}
	if entries, err := os.ReadDir(other); err != nil || len(entries) != 0 {
		t.Fatalf("unexpected writes: %v, %v", entries, err)
	}
}

func TestStatusReadOnly(t *testing.T) {
	root := newTestWorkspace(t)
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(root, "app")
	deep := filepath.Join(app, "src")
	other := filepath.Join(root, "other")
	for _, dir := range []string{layout.PylonDir(app), deep, other} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	old := flagJSON
	flagJSON = true
	t.Cleanup(func() { flagJSON = old })
	connected := workspaceStatus{Initialized: true, Root: realRoot}
	project := workspaceStatus{Initialized: true, Root: realRoot, Project: "app"}
	cases := map[string]workspaceStatus{root: connected, app: project, deep: project, other: connected, t.TempDir(): {}}
	if upper := filepath.Join(root, "APP"); dirExists(upper) {
		cases[upper] = project
	}
	for dir, want := range cases {
		flagWorkspace = dir
		cmd := newStatusCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		var got workspaceStatus
		if err := json.Unmarshal(buf.Bytes(), &got); err != nil || got != want {
			t.Fatalf("%s: got %s want %+v (%v)", dir, buf.String(), want, err)
		}
	}
	for _, path := range []string{layout.RootAgentsPath(root), layout.BuiltinDir(root), layout.ClaudeDir(root), layout.PylonDir(other)} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("unexpected path %s: %v", path, err)
		}
	}
}

func TestInvalidWorkspaceMarkerBlocksInitAndStatus(t *testing.T) {
	root := newTestWorkspace(t)
	marker := filepath.Join(layout.PylonDir(root), "config.yml")
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(marker, 0755); err != nil {
		t.Fatal(err)
	}
	flagWorkspace = filepath.Join(root, "nested")
	stubInitDoctorChecks(t, true)
	if err := newInitCmd().Execute(); err == nil {
		t.Fatal("accepted invalid parent marker")
	}
	if _, err := readWorkspaceStatus(); err == nil {
		t.Fatal("ignored invalid parent marker")
	}
	if _, err := os.Stat(flagWorkspace); !os.IsNotExist(err) {
		t.Fatal("created nested workspace")
	}
}

func TestStatusAndCommandsFollowSameWorkspace(t *testing.T) {
	outer := newTestWorkspace(t)
	actual := newTestWorkspace(t)
	app := filepath.Join(actual, "app")
	if err := os.MkdirAll(layout.PylonDir(app), 0755); err != nil {
		t.Fatal(err)
	}
	flagWorkspace = filepath.Join(outer, "link")
	if err := os.Symlink(app, flagWorkspace); err != nil {
		t.Fatal(err)
	}
	status, err := readWorkspaceStatus()
	if err != nil {
		t.Fatal(err)
	}
	root, err := resolveRoot()
	if err != nil {
		t.Fatal(err)
	}
	if root != status.Root || status.Project != "app" {
		t.Fatalf("root %q disagrees with status %+v", root, status)
	}
}
