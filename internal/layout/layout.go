// Package layout centralizes the well-known paths inside a pylon workspace.
// All ".pylon" / ".claude" path construction should go through these helpers
// so the directory layout is defined in exactly one place.
package layout

import "path/filepath"

// PylonDir returns the .pylon directory under the given workspace root.
func PylonDir(root string) string {
	return filepath.Join(root, ".pylon")
}

// MemoryDir returns the markdown memory store root (.pylon/memory).
func MemoryDir(root string) string {
	return filepath.Join(PylonDir(root), "memory")
}

// ProjectMemoryDir returns one project's memory directory (.pylon/memory/<project>).
func ProjectMemoryDir(root, project string) string {
	return filepath.Join(MemoryDir(root), project)
}

// BuiltinDir returns the pylon-owned resource directory (.pylon/builtin). It holds
// the embedded commands and reference manual, and is synced with them file by file
// — nothing user-authored lives here.
func BuiltinDir(root string) string {
	return filepath.Join(PylonDir(root), "builtin")
}

// ResourceDir returns the user-owned resource directory .pylon/<kind>
// (e.g. kind "agents", "skills", "commands").
func ResourceDir(root, kind string) string {
	return filepath.Join(PylonDir(root), filepath.FromSlash(kind))
}

// BuiltinResourceDir returns the pylon-owned resource directory .pylon/builtin/<kind>.
func BuiltinResourceDir(root, kind string) string {
	return filepath.Join(BuiltinDir(root), filepath.FromSlash(kind))
}

// CodexSkillsDir returns the repo-scoped codex skill discovery directory
// (.agents/skills) under the workspace root. Codex walks ancestor directories
// probing for this path and loads every SKILL.md inside as a workflow.
func CodexSkillsDir(root string) string {
	return filepath.Join(root, ".agents", "skills")
}

// CodexSkillLinkTarget points from .agents/skills to a generated workflow.
func CodexSkillLinkTarget(name string) string {
	return filepath.Join(BuiltinResourceDir(filepath.Join("..", ".."), "codex"), name)
}

// ClaudeDir returns the Claude CLI directory under the workspace root (.claude).
func ClaudeDir(root string) string {
	return filepath.Join(root, ".claude")
}

// ClaudeAgentsDir returns the Claude agent discovery directory (.claude/agents).
func ClaudeAgentsDir(root string) string {
	return filepath.Join(ClaudeDir(root), "agents")
}

// ClaudeCommandsDir returns the Claude slash command directory (.claude/commands).
func ClaudeCommandsDir(root string) string {
	return filepath.Join(ClaudeDir(root), "commands")
}

// AgentLinkTarget returns the relative symlink target used inside
// .claude/agents/ to point at the user-owned .pylon/agents/<name>.
func AgentLinkTarget(name string) string {
	return filepath.Join("..", "..", ".pylon", "agents", name)
}

// ClaudeSkillsDir returns the Claude skill discovery directory (.claude/skills).
func ClaudeSkillsDir(root string) string {
	return filepath.Join(ClaudeDir(root), "skills")
}

// SkillLinkTarget returns the relative symlink target used inside
// .claude/skills/ to point at the user-owned .pylon/skills/<name> directory.
func SkillLinkTarget(name string) string {
	return filepath.Join("..", "..", ".pylon", "skills", name)
}

// RootClaudePath returns the workspace-root CLAUDE.md (a thin @AGENTS.md import marker).
func RootClaudePath(root string) string {
	return filepath.Join(root, "CLAUDE.md")
}

// RootAgentsPath returns the workspace-root AGENTS.md (pylon-managed block + user content).
func RootAgentsPath(root string) string {
	return filepath.Join(root, "AGENTS.md")
}
