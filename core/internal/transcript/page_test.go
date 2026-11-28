package transcript

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ady-JK/paladin/core/internal/media"
)

func TestColdHistoryWindowDecodesOnlyRequestedTurns(t *testing.T) {
	store := NewStore(t.TempDir())
	sess, err := store.Create("/indexed", "p", "m")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 80; i++ {
		if err := sess.AppendTurn([]Message{UserMessage(fmt.Sprintf("q%d", i)), AssistantMessage(strings.Repeat("x", 256<<10))}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(sess.Dir, pageIndexFile)); err != nil {
		t.Fatal(err)
	}
	var bytesRead int64
	onPageDecode = func(_ string, _ int64, size int64) { bytesRead += size }
	t.Cleanup(func() { onPageDecode = nil })
	// There is no decoded-history cache here: a freshly loaded session reads
	// persisted byte offsets, even for a transcript above the old 16 MiB cap.
	fresh, err := store.Load("/indexed", sess.Meta.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	window, err := fresh.HistoryWindow(4, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	msgs, _ := Flatten(window.Turns)
	if window.Start != 156 || window.Total != 160 || len(msgs) != 4 || msgs[0].Content != "q78" {
		t.Fatalf("window: %+v, messages=%d", window, len(msgs))
	}
	if bytesRead > 600<<10 {
		t.Fatalf("cold page decoded %d bytes, want just two turns", bytesRead)
	}
}

func TestIndexedAuxiliaryReadsAvoidTranscriptDecode(t *testing.T) {
	sess := Session{Dir: t.TempDir()}
	image := &media.Image{Path: "/saved.png", SHA256: "hash"}
	name := "image_generation"
	if err := sess.AppendTurn([]Message{
		{Role: RoleUser, Content: "draw", Image: image},
		{Role: RoleTool, Name: &name, Content: `{"status":"completed","saved_path":"/generated.png"}`},
		AssistantMessage(strings.Repeat("x", 256<<10)),
	}); err != nil {
		t.Fatal(err)
	}
	decoded := 0
	onPageDecode = func(_ string, _, _ int64) { decoded++ }
	t.Cleanup(func() { onPageDecode = nil })
	latest, images, err := sess.ImageReferences(-1)
	if err != nil || latest != 0 || len(images) != 1 || images[0].Path != image.Path {
		t.Fatalf("images: %d %+v %v", latest, images, err)
	}
	allowed, err := sess.GeneratedImage("/generated.png")
	if err != nil || !allowed {
		t.Fatalf("generated: %v %v", allowed, err)
	}
	ref, err := sess.RecordedImage(image.Path)
	if err != nil || ref == nil || ref.SHA256 != image.SHA256 {
		t.Fatalf("recorded: %+v %v", ref, err)
	}
	candidates, err := sess.RepairCandidates()
	if err != nil || len(candidates) != 0 || decoded != 0 {
		t.Fatalf("repair: %d candidates, %d decodes, %v", len(candidates), decoded, err)
	}
}

func TestHistoryWindowLegacyLinesAndFileIdentity(t *testing.T) {
	sess := Session{Dir: t.TempDir()}
	path := filepath.Join(sess.Dir, "messages.jsonl")
	var legacy []byte
	for _, msg := range []Message{UserMessage("old"), AssistantMessage("answer")} {
		line, err := json.Marshal(msg)
		if err != nil {
			t.Fatal(err)
		}
		legacy = append(legacy, line...)
		legacy = append(legacy, '\n')
	}
	legacy = append(legacy, []byte("invalid complete line\n{\"truncated\"")...)
	if err := os.WriteFile(path, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	window, err := sess.HistoryWindow(1, 0, -1)
	if err != nil || window.Total != 2 || len(window.Turns) != 2 {
		t.Fatalf("legacy page: %+v %v", window, err)
	}
	// Appending repairs the torn tail; the old offsets must not survive it.
	if err := sess.AppendTurn([]Message{UserMessage("next"), AssistantMessage("reply")}); err != nil {
		t.Fatal(err)
	}
	window, err = sess.HistoryWindow(1, 0, -1)
	if err != nil || window.Total != 4 || window.Turns[0].Messages[0].Content != "next" {
		t.Fatalf("legacy append: %+v %v", window, err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Equal length and timestamp are insufficient after an atomic replacement.
	data = []byte(strings.ReplaceAll(string(data), "next", "edit"))
	if err := atomicWrite(sess.Dir, "messages.jsonl", data); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	window, err = sess.HistoryWindow(1, 0, -1)
	if err != nil || window.Turns[0].Messages[0].Content != "edit" {
		t.Fatalf("file identity: %+v %v", window, err)
	}
}

func BenchmarkColdHistoryPage(b *testing.B) {
	sess := Session{Dir: b.TempDir()}
	for i := 0; i < 80; i++ {
		if err := sess.AppendTurn([]Message{UserMessage(fmt.Sprintf("q%d", i)), AssistantMessage(strings.Repeat("x", 256<<10))}); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("full-decode", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := sess.HistoryTurns(); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("indexed", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := sess.HistoryWindow(4, 0, -1); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func TestHistoryWindowRebuildsCorruptAndReplacedIndexes(t *testing.T) {
	sess := Session{Dir: t.TempDir()}
	if err := sess.AppendTurn([]Message{UserMessage("old"), AssistantMessage("answer")}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sess.Dir, pageIndexFile), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	window, err := sess.HistoryWindow(1, 0, -1)
	if err != nil || window.Total != 2 {
		t.Fatalf("corrupt index: %+v %v", window, err)
	}
	if err := sess.ReplaceTurns([]Turn{{Messages: []Message{UserMessage("new"), AssistantMessage("reply")}}}); err != nil {
		t.Fatal(err)
	}
	window, err = sess.HistoryWindow(1, 0, -1)
	if err != nil || window.Turns[0].Messages[0].Content != "new" {
		t.Fatalf("replacement: %+v %v", window, err)
	}
}
