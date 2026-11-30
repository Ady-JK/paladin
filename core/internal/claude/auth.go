package claude

import (
	"context"
	"fmt"
	"os/exec"
	"time"
)

// AuthStatus reads the CLI's sign-in metadata without starting a conversation.
func AuthStatus(ctx context.Context, bin string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, bin, "auth", "status")
	prepareProcess(cmd)
	// Killing only the leader leaves a descendant holding Output's pipes open.
	cmd.Cancel = func() error { killProcess(cmd); return nil }
	cmd.WaitDelay = 2 * time.Second
	data, err := cmd.Output()
	if err != nil {
		return data, fmt.Errorf("claude auth status: %w", err)
	}
	return data, nil
}
