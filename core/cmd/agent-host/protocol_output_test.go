package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func protocolOutputLines(t *testing.T, text string) []map[string]any {
	t.Helper()
	if text == "" {
		return nil
	}
	if !strings.HasSuffix(text, "\n") {
		t.Fatalf("unterminated JSONL frame: %q", text)
	}
	var result []map[string]any
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		var value map[string]any
		if err := json.Unmarshal([]byte(line), &value); err != nil {
			t.Fatalf("invalid JSONL frame: %q: %v", line, err)
		}
		result = append(result, value)
	}
	return result
}

func TestProtocolOutputUsesItsWriterAndResponseEncoding(t *testing.T) {
	var firstBytes, secondBytes bytes.Buffer
	first, second := newProtocolOutput(&firstBytes), newProtocolOutput(&secondBytes)
	first.emit(map[string]string{"event": "fixture/direct", "text": "line\n<>&☃"})
	second.emitResponse(okResponse(json.RawMessage("\"bad\""), math.NaN()))
	first.notices.push(map[string]string{"event": "fixture/notice"})
	first.notices.flush()
	second.notices.flush()
	one, two := protocolOutputLines(t, firstBytes.String()), protocolOutputLines(t, secondBytes.String())
	if len(one) != 2 || one[0]["event"] != "fixture/direct" || one[0]["text"] != "line\n<>&☃" || one[1]["event"] != "fixture/notice" {
		t.Fatalf("direct/queued output crossed writer boundaries: %v", one)
	}
	if !strings.Contains(firstBytes.String(), "<>&") {
		t.Fatalf("JSONL unexpectedly HTML-escaped text: %q", firstBytes.String())
	}
	if len(two) != 1 || two[0]["id"] != "bad" || two[0]["ok"] != false {
		t.Fatalf("unencodable response lost its id or error status: %v", two)
	}
	if message, ok := two[0]["error"].(string); !ok || !strings.HasPrefix(message, "encode response: ") {
		t.Fatalf("response encoding fallback changed: %v", two)
	}
}

// Yielding after each byte exposes concurrent frame writes to this stream.
type fragmentedProtocolWriter struct{ data []byte }

func (w *fragmentedProtocolWriter) Write(data []byte) (int, error) {
	for _, b := range data {
		w.data = append(w.data, b)
		runtime.Gosched()
	}
	return len(data), nil
}

func TestProtocolOutputSerializesConcurrentFrames(t *testing.T) {
	writer := &fragmentedProtocolWriter{}
	output := newProtocolOutput(writer)
	const count = 32
	var workers sync.WaitGroup
	for i := range count {
		workers.Add(1)
		go func() {
			defer workers.Done()
			output.emitResponse(okResponse(json.RawMessage(fmt.Sprint(i)), i))
		}()
		output.notices.push(map[string]any{"event": "fixture/notice", "index": i})
	}
	workers.Wait()
	output.notices.flush()
	lines := protocolOutputLines(t, string(writer.data))
	if len(lines) != 2*count {
		t.Fatalf("frames = %d, want %d", len(lines), 2*count)
	}
	seen, notices := make(map[int]bool), 0
	for _, line := range lines {
		if line["event"] == "fixture/notice" {
			if line["index"] != float64(notices) {
				t.Fatalf("notice order changed at %d: %v", notices, line)
			}
			notices++
			continue
		}
		id, ok := line["id"].(float64)
		if !ok || id < 0 || id >= count || seen[int(id)] || line["ok"] != true || line["result"] != id {
			t.Fatalf("response frame changed or repeated: %v", line)
		}
		seen[int(id)] = true
	}
	if notices != count || len(seen) != count {
		t.Fatalf("lost frames: notices=%d, responses=%d", notices, len(seen))
	}
}

type blockedProtocolWriter struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (w *blockedProtocolWriter) Write(data []byte) (int, error) {
	w.once.Do(func() { close(w.started) })
	<-w.release
	return len(data), nil
}

func TestProtocolOutputBackpressureIsOwnedPerStream(t *testing.T) {
	writer := &blockedProtocolWriter{started: make(chan struct{}), release: make(chan struct{})}
	first := newProtocolOutput(writer)
	var secondBytes bytes.Buffer
	second := newProtocolOutput(&secondBytes)
	unblock := sync.OnceFunc(func() { close(writer.release) })
	var workers sync.WaitGroup
	defer func() {
		unblock()
		workers.Wait()
		first.notices.flush()
		second.notices.flush()
	}()
	directDone := make(chan struct{})
	workers.Add(1)
	go func() { defer workers.Done(); first.emit(map[string]bool{"blocked": true}); close(directDone) }()
	select {
	case <-writer.started:
	case <-time.After(time.Second):
		t.Fatal("direct output did not reach its writer")
	}
	pushed := make(chan struct{})
	workers.Add(1)
	go func() { defer workers.Done(); first.notices.push(map[string]bool{"queued": true}); close(pushed) }()
	select {
	case <-pushed:
	case <-time.After(time.Second):
		t.Fatal("queued notice blocked its publisher on the stream")
	}
	independent := make(chan struct{})
	workers.Add(1)
	go func() {
		defer workers.Done()
		second.emitResponse(okResponse(json.RawMessage("1"), true))
		close(independent)
	}()
	select {
	case <-independent:
	case <-time.After(time.Second):
		t.Fatal("one blocked output stopped another host's stream")
	}
	select {
	case <-directDone:
		t.Error("direct output returned before its writer was released")
	default:
	}
	lines := protocolOutputLines(t, secondBytes.String())
	if len(lines) != 1 || lines[0]["ok"] != true {
		t.Fatalf("independent stream output changed: %v", lines)
	}
}

type protocolWriterFunc func([]byte) (int, error)

func (f protocolWriterFunc) Write(data []byte) (int, error) { return f(data) }

func TestProtocolOutputRetainsBestEffortWriteFailurePolicy(t *testing.T) {
	calls := 0
	output := newProtocolOutput(protocolWriterFunc(func([]byte) (int, error) {
		calls++
		return 0, errors.New("fixture pipe failure")
	}))
	output.emit(map[string]bool{"event": true})
	output.emitResponse(okResponse(json.RawMessage("1"), false))
	output.notices.push(map[string]bool{"notice": true})
	output.notices.flush()
	if calls != 3 {
		t.Fatalf("failed output was retried or skipped: %d writes, want 3", calls)
	}
}
