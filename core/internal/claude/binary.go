package claude

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
)

const BinEnv = "PALADIN_CLAUDE_BIN"

func FindBinary() (string, error) {
	if p := os.Getenv(BinEnv); p != "" {
		return exec.LookPath(p)
	}
	if p, err := exec.LookPath("claude"); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	name := "claude"
	if os.PathSeparator == '\\' {
		name += ".exe"
	}
	p := filepath.Join(home, ".local", "bin", name)
	if st, err := os.Stat(p); err == nil && !st.IsDir() {
		return p, nil
	}
	return "", errors.New("claude Code is not installed: install the Claude Code CLI and sign in with `claude auth login`")
}
