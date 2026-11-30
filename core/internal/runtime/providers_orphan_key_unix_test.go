//go:build unix

package runtime

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/config"
)

// deleteFailsKeyStore stores keys normally but cannot remove them.
type deleteFailsKeyStore struct {
	*config.MemoryKeyStore
	err error
}

func (k deleteFailsKeyStore) Delete(string) error { return k.err }

func TestAddProviderReportsAnOrphanedKeyItCouldNotRemove(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a read-only directory does not stop root")
	}
	dir := t.TempDir()
	removeErr := errors.New("keychain is locked")
	rt := WithKeyStore(dir, config.NewConfig(dir), deleteFailsKeyStore{config.NewMemoryKeyStore(), removeErr})
	t.Cleanup(func() { rt.ShutdownTurns(time.Second) })
	// Seed the catalog, then make the next catalog write fail after the key is stored.
	if _, err := rt.store.LoadProviders(); err != nil {
		t.Fatal(err)
	}
	configDir := filepath.Join(dir, "config")
	if err := os.Chmod(configDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(configDir, 0o700) })

	_, err := rt.AddProvider(config.ProviderInput{Name: "local", ApiURL: "http://127.0.0.1:1/v1", ApiKey: "sk-secret-value", ApiType: "openai"})
	if err == nil {
		t.Fatal("AddProvider succeeded although the catalog could not be written")
	}
	if errors.Is(err, removeErr) {
		t.Fatalf("the cleanup failure replaced the primary error: %v", err)
	}
	log, readErr := os.ReadFile(filepath.Join(dir, "logs", "errors.log"))
	if readErr != nil {
		t.Fatalf("the orphaned key was not reported: %v", readErr)
	}
	for _, want := range []string{"local", removeErr.Error()} {
		if !strings.Contains(string(log), want) {
			t.Errorf("error log is missing %q:\n%s", want, log)
		}
	}
	if strings.Contains(string(log), "sk-secret-value") {
		t.Errorf("the error log contains the key:\n%s", log)
	}
}
