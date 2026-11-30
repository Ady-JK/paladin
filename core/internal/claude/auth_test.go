package claude

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestAuthStatusPreservesContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	data, err := AuthStatus(ctx, filepath.Join(t.TempDir(), "missing-claude"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("auth status error = %v, want context cancellation", err)
	}
	if len(data) != 0 {
		t.Fatalf("cancelled auth status returned %d bytes", len(data))
	}
}
