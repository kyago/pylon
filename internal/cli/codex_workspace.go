package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kyago/pylon/internal/layout"
)

const codexSkillMarker = "<!-- pylon-generated-skill -->"

// Only these workflows are intended for direct invocation. In particular,
// cleanup can delete merged branches and must never be selected implicitly.
var codexCommands = []string{"pl-cleanup", "pl-add-project", "pl-project-list"}

func codexBuiltinFiles(root string) ([]builtinFile, error) {
	var files []builtinFile
	for _, name := range codexCommands {
		command, err := embeddedCommands.ReadFile("commands/" + name + ".md")
		if err != nil {
			return nil, err
		}
		body, ok := strings.CutPrefix(strings.ReplaceAll(string(command), "\r\n", "\n"), "---\n")
		if !ok {
			return nil, fmt.Errorf("%s 커맨드의 머리말이 없습니다", name)
		}
		skill := "---\nname: " + name + "\n" + body
		if name == "pl-add-project" {
			skill = strings.Replace(skill, "## 입력", "## 입력\n스킬 호출 뒤에 사용자가 제공한 인자를 `$ARGUMENTS` 자리에 전달합니다. 셸 환경 변수로 해석하지 않습니다.\n", 1)
		}
		// A redirected output could otherwise overwrite an unrelated SKILL.md
		// before the builtin directory walk notices the symlink.
		base := layout.BuiltinResourceDir(root, "codex")
		skillDir := filepath.Join(base, name)
		agents := filepath.Join(skillDir, "agents")
		for _, p := range []string{layout.BuiltinDir(root), base, skillDir, filepath.Join(skillDir, "SKILL.md"), agents, filepath.Join(agents, "openai.yaml")} {
			if info, err := os.Lstat(p); err == nil && info.Mode()&os.ModeSymlink != 0 {
				return nil, fmt.Errorf("내장 Codex 스킬 경로가 심링크입니다: %s", p)
			} else if err != nil && !os.IsNotExist(err) {
				return nil, err
			}
		}
		dir := "codex/" + name + "/"
		files = append(files, builtinFile{rel: dir + "SKILL.md", content: []byte(skill)},
			builtinFile{rel: dir + "agents/openai.yaml", content: []byte("policy:\n  allow_implicit_invocation: false\n")})
	}
	return files, nil
}

// Never follow an .agents or skills directory redirected to a shared location.
func localCodexSkills(root string) bool {
	dir := layout.CodexSkillsDir(root)
	for _, p := range []string{filepath.Dir(dir), dir} {
		info, err := os.Lstat(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.IsDir() {
			return false
		}
	}
	return true
}

// Return only individual files or links. A legacy skill may now contain user assets.
func managedCodexSkills(root string) []string {
	if !localCodexSkills(root) {
		return nil
	}
	dir := layout.CodexSkillsDir(root)
	entries, _ := os.ReadDir(dir)
	var paths []string
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(dir, name)
		if target, err := os.Readlink(path); err == nil && slices.Contains(codexCommands, name) && target == layout.CodexSkillLinkTarget(name) {
			paths = append(paths, path)
			continue
		}
		// Older releases also generated pointers for unprefixed user commands.
		if !entry.IsDir() {
			continue
		}
		file := filepath.Join(path, "SKILL.md")
		if info, err := os.Lstat(file); err != nil || !info.Mode().IsRegular() {
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		body, ok := bytes.CutPrefix(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")), []byte("---\n"))
		if !ok {
			continue
		}
		_, body, ok = bytes.Cut(body, []byte("\n---\n"))
		if ok && bytes.HasPrefix(body, []byte(codexSkillMarker+"\n")) {
			paths = append(paths, file)
		}
	}
	return paths
}

func removeCodexSkill(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	if filepath.Base(path) == "SKILL.md" {
		_ = os.Remove(filepath.Dir(path)) // Only succeeds if no user files remain.
	}
	return nil
}

func syncCodexSkills(root string, enabled bool) error {
	if !localCodexSkills(root) {
		if enabled {
			fmt.Fprintln(os.Stderr, "경고: .agents 또는 .agents/skills가 로컬 디렉터리가 아니어서 Codex 스킬 연결을 건너뜁니다")
		}
		return nil
	}
	for _, path := range managedCodexSkills(root) {
		if enabled && filepath.Base(path) != "SKILL.md" {
			continue
		}
		if err := removeCodexSkill(path); err != nil {
			return err
		}
	}
	if !enabled {
		return nil
	}
	dir := layout.CodexSkillsDir(root)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	for _, name := range codexCommands {
		path := filepath.Join(dir, name)
		target := layout.CodexSkillLinkTarget(name)
		if err := os.Symlink(target, path); err != nil {
			if !os.IsExist(err) {
				return err
			}
			if cur, _ := os.Readlink(path); cur != target {
				fmt.Fprintf(os.Stderr, "경고: %s이 이미 있어 Codex 스킬 연결을 건너뜁니다\n", path)
			}
		}
	}
	return nil
}
