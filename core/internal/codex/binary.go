package codex

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// BinEnv overrides the codex executable (tests point it at a fake).
const BinEnv = "PALADIN_CODEX_BIN"

// applicationDirs lists where desktop apps are installed (a variable so tests
// can point it elsewhere).
var applicationDirs = func(home string) []string {
	dirs := []string{"/Applications"}
	if home != "" {
		dirs = append(dirs, home+"/Applications")
	}
	return dirs
}

// bundledCLI is where a desktop app keeps its own copy of the CLI, under the
// app's folder: the Codex desktop app, now shipped inside ChatGPT.app, carries
// one and puts nothing on PATH.
var bundledCLI = []string{"Contents/Resources/codex-cli/bin/codex", "Contents/Resources/codex"}

// FindBinary locates the codex executable: PALADIN_CODEX_BIN, then PATH, then the
// PATH of the user's own shell (where pnpm, nvm or Volta put it), then the places
// GUI apps usually find it, then the CLI bundled inside an installed Codex or
// ChatGPT desktop app.
func FindBinary() (string, error) {
	if bin := strings.TrimSpace(os.Getenv(BinEnv)); bin != "" {
		path, err := exec.LookPath(bin)
		if err != nil {
			return "", fmt.Errorf("codex CLI unavailable (%s): %w", BinEnv, err)
		}
		return path, nil
	}
	if path, err := exec.LookPath("codex"); err == nil {
		return path, nil
	}
	// The user's own shell knows where their install is (pnpm, nvm, Volta).
	if path, ok := lookPathIn("codex", shellPATH()); ok {
		return path, nil
	}
	home, _ := os.UserHomeDir()
	candidates := []string{"/usr/local/bin/codex", "/opt/homebrew/bin/codex", "/usr/bin/codex"}
	if home != "" {
		candidates = append(candidates,
			home+"/.local/bin/codex", home+"/.codex/bin/codex", home+"/.npm-global/bin/codex",
			home+"/.bun/bin/codex", home+"/.volta/bin/codex")
	}
	for _, dir := range applicationDirs(home) {
		for _, rel := range bundledCLI {
			// Glob returns the matches sorted, so the choice is the same every time.
			matches, _ := filepath.Glob(filepath.Join(dir, "*.app", rel))
			candidates = append(candidates, matches...)
		}
	}
	for _, c := range candidates {
		if path, err := exec.LookPath(c); err == nil {
			return path, nil
		}
	}
	return "", errors.New("codex CLI not found: install the Codex app or the CLI (npm i -g @openai/codex) and run `codex login`")
}
