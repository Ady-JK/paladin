package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Ady-JK/paladin/core/internal/atomicfile"
)

func TestIDEFileRPC(t *testing.T) {
	host := startHost(t, buildHost(t), t.TempDir())
	cwd := t.TempDir()
	path := filepath.Join(cwd, "hello.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	read := host.call("read", "ideReadFile", map[string]any{"cwd": cwd, "path": path})
	if read["ok"] != true {
		t.Fatalf("read: %v", read)
	}
	file := read["result"].(map[string]any)
	missing := host.call("missing", "ideSaveFile", map[string]any{"cwd": cwd, "path": path, "version": file["version"]})
	if missing["ok"] == true {
		t.Fatalf("save without content succeeded: %v", missing)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "package main\n" {
		t.Fatalf("missing content changed file: %q %v", data, err)
	}
	save := host.call("save", "ideSaveFile", map[string]any{"cwd": cwd, "path": path, "content": "package app\n", "version": file["version"]})
	if save["ok"] != true {
		t.Fatalf("save: %v", save)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "package app\n" {
		t.Fatalf("written file: %q %v", data, err)
	}
	conflict := host.call("conflict", "ideSaveFile", map[string]any{"cwd": cwd, "path": path, "content": "stale\n", "version": file["version"]})
	if conflict["ok"] == true {
		t.Fatalf("stale save succeeded: %v", conflict)
	}
}

func TestStdioIDEWorkspaceEditingAndRecovery(t *testing.T) {
	root, cwd, dataDir := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("PALADIN_CODEX_BIN", filepath.Join(root, "missing-codex"))
	t.Setenv("PALADIN_CLAUDE_BIN", filepath.Join(root, "missing-claude"))
	t.Setenv("PALADIN_SNAPSHOTS", "off")
	path := filepath.Join(cwd, "notes.paladin-unknown")
	if err := atomicfile.Write(path, []byte("wire needle\n")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(cwd, ".drafts"), 0o700); err != nil {
		t.Fatal(err)
	}
	bin := buildHost(t)
	host := startLiveHost(t, bin, dataDir)
	read := host.call("ideReadFile", map[string]string{"cwd": cwd, "path": path})["result"].(map[string]any)
	if read["content"] != "wire needle\n" || read["version"] == "" {
		t.Fatalf("file read changed: %v", read)
	}
	host.call("ideExplorerSettingsSet", map[string]any{"cwd": cwd, "hideIgnored": "true", "hideDotFolders": true})
	settings := host.call("ideExplorerSettingsGet", map[string]string{"cwd": cwd})["result"]
	if !reflect.DeepEqual(settings, map[string]any{"hideIgnored": false, "hideDotFolders": true}) {
		t.Fatalf("lenient Explorer flags changed: %v", settings)
	}
	listing := host.call("ideList", map[string]any{"cwd": cwd, "path": cwd, "hideIgnored": "true", "hideDotFolders": true})["result"].(map[string]any)
	files, dirs := listing["files"].([]any), listing["directories"].([]any)
	if len(dirs) != 0 || len(files) != 1 || files[0].(map[string]any)["name"] != filepath.Base(path) {
		t.Fatalf("Explorer filtering changed: %v", listing)
	}
	search := host.call("ideSearch", map[string]string{"cwd": cwd, "query": "wire needle"})["result"].(map[string]any)
	hits := search["hits"].([]any)
	if len(hits) != 1 || hits[0].(map[string]any)["text"] != "wire needle" || search["truncated"] != false {
		t.Fatalf("workspace search changed: %v", search)
	}
	diagnostics := host.call("ideDiagnose", map[string]string{"cwd": cwd, "path": path, "content": ""})["result"].(map[string]any)
	if diagnostics["state"] != "unavailable" || len(diagnostics["diagnostics"].([]any)) != 0 {
		t.Fatalf("empty editor buffer or unavailable-server response changed: %v", diagnostics)
	}
	statuses := host.call("ideFileStatuses", map[string]any{"cwd": cwd, "files": []any{
		map[string]any{"path": path, "version": read["version"]},
		map[string]any{"path": path, "version": "old-version"},
		map[string]string{"path": filepath.Join(t.TempDir(), "missing.paladin-unknown")},
	}})["result"].([]any)
	if len(statuses) != 3 || statuses[0].(map[string]any)["state"] != "same" || statuses[1].(map[string]any)["state"] != "changed" || statuses[2].(map[string]any)["state"] != "unavailable" {
		t.Fatalf("file status order or states changed: %v", statuses)
	}
	if initial := host.call("ideLayoutGet", map[string]string{"cwd": cwd})["result"]; initial != nil {
		t.Fatalf("initial layout = %v, want null", initial)
	}
	layout := map[string]any{"tabs": []any{path}, "drafts": map[string]any{path: "Recover this draft"}, "futureField": true}
	host.call("ideLayoutSet", map[string]any{"cwd": cwd, "layout": layout})
	if got := host.call("ideLayoutGet", map[string]string{"cwd": cwd})["result"]; !reflect.DeepEqual(got, layout) {
		t.Fatalf("layout round trip changed: %v", got)
	}
	empty := host.call("ideSaveFile", map[string]any{"cwd": cwd, "path": path, "content": "", "version": read["version"], "futureField": true})["result"].(map[string]any)
	if empty["content"] != "" || empty["version"] == read["version"] {
		t.Fatalf("explicit empty-file save changed: %v", empty)
	}
	stale := host.callRaw("ideSaveFile", map[string]any{"cwd": cwd, "path": path, "content": "Stale write", "version": read["version"]})
	if stale["ok"] != false || stale["error"] != "file changed on disk; reopen it before saving" {
		t.Fatalf("stale save response changed: %v", stale)
	}
	if data, err := os.ReadFile(path); err != nil || len(data) != 0 {
		t.Fatalf("empty save or failed stale-write isolation changed: %q, %v", data, err)
	}
	stopLiveHost(t, host)
	reopened := startLiveHost(t, bin, dataDir)
	if got := reopened.call("ideLayoutGet", map[string]string{"cwd": cwd})["result"]; !reflect.DeepEqual(got, layout) {
		t.Fatalf("draft recovery after restart changed: %v", got)
	}
	if got := reopened.call("ideExplorerSettingsGet", map[string]string{"cwd": cwd})["result"]; !reflect.DeepEqual(got, settings) {
		t.Fatalf("Explorer settings after restart changed: %v", got)
	}
	if got := reopened.call("ideReadFile", map[string]string{"cwd": cwd, "path": path})["result"].(map[string]any); got["content"] != "" || got["version"] != empty["version"] {
		t.Fatalf("empty file after restart changed: %v", got)
	}
	stopLiveHost(t, reopened)
}
