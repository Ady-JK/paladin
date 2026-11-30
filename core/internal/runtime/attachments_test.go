package runtime

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ady-JK/paladin/core/internal/agent"
	"github.com/Ady-JK/paladin/core/internal/media"
	"github.com/Ady-JK/paladin/core/internal/session"
	"github.com/Ady-JK/paladin/core/internal/transcript"
)

func TestSessionImageReadsLiveCodexGenerationBeforePersist(t *testing.T) {
	rt, _ := testRuntime(t)
	id, cwd := openCodex(t, rt)
	const pixel = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/lXcAAAAASUVORK5CYII="
	data, err := base64.StdEncoding.DecodeString(pixel)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "live.png")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]string{"status": "completed", "saved_path": path})
	if err != nil {
		t.Fatal(err)
	}
	hub, runs, log := newTestHub(t, 1)
	rt.hub = hub
	release := make(chan struct{})
	defer close(release)
	runs.behavior["draw"] = func(ctx context.Context, gate func(func() error), tx chan<- agent.ChatChunk) (agent.ChatOutcome, error) {
		tx <- agent.ChatChunk{Tool: &agent.ToolActivity{ID: "img", Name: "image_generation", Status: session.ToolOK, Result: string(body)}}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return agent.ChatOutcome{}, nil
	}
	submit(t, hub, id, "draw")
	log.waitFor(t, "generated image", func(events []TurnEvent) bool {
		for _, event := range events {
			if event.Tool != nil && event.Tool.ID == "img" {
				return true
			}
		}
		return false
	})
	url, err := rt.SessionImage(id, cwd, path)
	if err != nil || !strings.HasPrefix(url, "data:image/png;base64,") {
		t.Fatalf("live image: %v", err)
	}
	if _, err := rt.SessionImage(id, cwd, filepath.Join(t.TempDir(), "unknown.png")); err == nil {
		t.Fatal("accepted unrecorded path")
	}
}

func TestSessionImageReadsOnlyCompletedCodexGenerationPaths(t *testing.T) {
	rt, _ := testRuntime(t)
	id, cwd := openCodex(t, rt)
	const pixel = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/lXcAAAAASUVORK5CYII="
	data, err := base64.StdEncoding.DecodeString(pixel)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "generated.png")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	stored, err := rt.transcripts.Load(cwd, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, status    string
		failed, allowed bool
	}{
		{"read", "completed", false, false},
		{"image_generation", "in_progress", false, false},
		{"image_generation", "completed", true, false},
		{"image_generation", "completed", false, true},
	} {
		body, err := json.Marshal(map[string]string{"status": tc.status, "saved_path": path})
		if err != nil {
			t.Fatal(err)
		}
		if err := stored.ReplaceTurns([]transcript.Turn{{Messages: []transcript.Message{{Role: transcript.RoleTool, Name: &tc.name, Content: string(body), IsError: tc.failed}}}}); err != nil {
			t.Fatal(err)
		}
		url, err := rt.SessionImage(id, cwd, path)
		if tc.allowed && (err != nil || !strings.HasPrefix(url, "data:image/png;base64,")) {
			t.Fatalf("completed image: %v", err)
		}
		if !tc.allowed && err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
	other, otherCwd := openCodex(t, rt)
	if _, err := rt.SessionImage(other, otherCwd, path); err == nil {
		t.Fatal("accepted another session's image")
	}
}

func TestTaggedImageIsCopiedFromOutsideWorkspace(t *testing.T) {
	const pixel = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/lXcAAAAASUVORK5CYII="
	rt, dir := testRuntime(t)
	if err := rt.store.Keys.Set("litellm", "test-key"); err != nil {
		t.Fatal(err)
	}
	sess, err := rt.OpenSession("", dir)
	if err != nil {
		t.Fatal(err)
	}
	data, err := base64.StdEncoding.DecodeString(pixel)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "screenshot.png")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	ref, err := rt.SaveTaggedImage(sess.SessionID, dir, path)
	if err != nil || ref == nil || ref.Image == nil || ref.Path == path {
		t.Fatalf("attachment: %+v, %v", ref, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.SessionAttachment(sess.SessionID, dir, ref.ID); err != nil {
		t.Fatal(err)
	}
}

func TestSessionAttachmentCopiesAndRestrictsImage(t *testing.T) {
	const pixel = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/lXcAAAAASUVORK5CYII="
	rt, dir := testRuntime(t)
	if err := rt.store.Keys.Set("openrouter", "sk-test"); err != nil {
		t.Fatal(err)
	}
	sess, err := rt.OpenSession("", dir)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := rt.SaveAttachment(sess.SessionID, dir, "pixel.png", pixel)
	if err != nil {
		t.Fatal(err)
	}
	if ref.Name != "pixel.png" || ref.Image == nil || filepath.Base(filepath.Dir(ref.Path)) != "attachments" {
		t.Fatalf("bad ref: %+v", ref)
	}
	got, err := rt.SessionAttachment(sess.SessionID, dir, ref.ID)
	if err != nil || got.ID != ref.ID {
		t.Fatalf("read ref: %+v, %v", got, err)
	}
	stored, err := rt.transcripts.Load(dir, sess.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := stored.AppendTurn([]transcript.Message{{Role: transcript.RoleUser, Content: "see image", Attachments: []media.Attachment{*ref}}}); err != nil {
		t.Fatal(err)
	}
	dataURL, err := rt.SessionImage(sess.SessionID, dir, ref.Path)
	if err != nil || !strings.HasPrefix(dataURL, "data:image/png;base64,") {
		t.Fatalf("image URL: %v", err)
	}
	// Replayed context is hidden from the image list, but its recorded path
	// remains readable (for example, an earlier generated screenshot link).
	if err := stored.ReplaceTurns([]transcript.Turn{{Messages: []transcript.Message{{Role: transcript.RoleUser, Replay: true, Attachments: []media.Attachment{*ref}}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.SessionImage(sess.SessionID, dir, ref.Path); err != nil {
		t.Fatalf("recorded replay image: %v", err)
	}
	images, err := rt.SessionImages(sess.SessionID, dir)
	if err != nil || len(images.Images) != 0 {
		t.Fatalf("hidden replay image: %+v %v", images, err)
	}
	if _, err := rt.SessionImage(sess.SessionID, dir, "/tmp/elsewhere.png"); err == nil {
		t.Fatal("outside path accepted")
	}
	if _, err := rt.SessionAttachment(sess.SessionID, dir, "../bad"); err == nil {
		t.Fatal("path traversal accepted")
	}
	original, err := os.ReadFile(ref.Path)
	if err != nil {
		t.Fatal(err)
	}
	original[len(original)-1] ^= 1
	if err := os.WriteFile(ref.Path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.SessionAttachment(sess.SessionID, dir, ref.ID); err == nil {
		t.Fatal("changed file accepted")
	}
	if _, err := rt.SaveAttachment(sess.SessionID, dir, "bad", base64.StdEncoding.EncodeToString(make([]byte, maxAttachmentBytes+1))); err == nil {
		t.Fatal("oversized upload accepted")
	}
}

// A tagged path may be anywhere (a screenshot on the desktop), so the only
// guard is that the bytes really are an image: anything else is not copied.
func TestSaveTaggedImageCopiesOnlyRealImages(t *testing.T) {
	rt, dir := testRuntime(t)
	if err := rt.store.Keys.Set("litellm", "test-key"); err != nil {
		t.Fatal(err)
	}
	sess, err := rt.OpenSession("", dir)
	if err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(secret, []byte("not an image: password=hunter2"), 0600); err != nil {
		t.Fatal(err)
	}
	ref, err := rt.SaveTaggedImage(sess.SessionID, dir, secret)
	if err != nil || ref != nil {
		t.Fatalf("a text file produced %+v, %v; want no attachment and no error", ref, err)
	}
	saved, err := rt.transcripts.Load(dir, sess.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(filepath.Join(saved.Dir, "attachments")); err == nil && len(entries) != 0 {
		t.Fatalf("a non-image was copied into the session: %v", entries)
	}
	if _, err := rt.SaveTaggedImage(sess.SessionID, dir, "relative/shot.png"); err == nil {
		t.Fatal("a relative path was accepted")
	}
}
