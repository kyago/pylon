package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kyago/pylon/internal/config"
	"github.com/spf13/cobra"
)

type workspaceStatus struct {
	Initialized bool   `json:"initialized"`
	Root        string `json:"root"`
	Project     string `json:"project"`
}

func newStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "파일 변경 없이 워크스페이스 루트와 현재 프로젝트 확인",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			status, err := readWorkspaceStatus()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if flagJSON {
				return json.NewEncoder(out).Encode(status)
			}
			if !status.Initialized {
				fmt.Fprintln(out, "연결된 워크스페이스가 없습니다.")
				return nil
			}
			fmt.Fprintf(out, "워크스페이스: %s\n", status.Root)
			if status.Project != "" {
				fmt.Fprintf(out, "프로젝트: %s\n", status.Project)
			}
			return nil
		},
	}
}

func readWorkspaceStatus() (workspaceStatus, error) {
	var status workspaceStatus
	dir, err := workspaceTarget()
	if err != nil {
		return status, err
	}
	root, err := config.FindWorkspaceRoot(dir)
	if errors.Is(err, config.ErrNoWorkspace) {
		return status, nil
	}
	if err != nil {
		return status, err
	}
	if _, err := config.LoadSettings(root); err != nil {
		return status, fmt.Errorf("워크스페이스 설정 확인 실패: %w", err)
	}
	status = workspaceStatus{Initialized: true, Root: root}
	if root == dir {
		return status, nil
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return status, err
	}
	child, _, _ := strings.Cut(rel, string(filepath.Separator))
	info, err := os.Stat(filepath.Join(root, child))
	if err != nil {
		return status, err
	}
	projects, err := config.DiscoverProjects(root)
	if err != nil {
		return status, err
	}
	for _, project := range projects {
		candidate, err := os.Stat(project.Path)
		if err != nil {
			return status, err
		}
		if os.SameFile(info, candidate) {
			status.Project = project.Name
			break
		}
	}
	return status, nil
}
