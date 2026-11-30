package codex

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

func bareClient(t *testing.T, cmd *exec.Cmd) *Client {
	t.Helper()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	setProcAttr(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c := newClient(cmd, stdin, &tail{max: 256})
	t.Cleanup(func() {
		c.Close()
		_ = cmd.Wait() // The fixture owns reaping the process it started.
	})
	return c
}

// An app-server that stops reading its input must not hang the caller: the
// write gives up, the process is retired and every waiter is released.
func TestWriteToAnAppServerThatStoppedReadingFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sleep")
	}
	c := bareClient(t, exec.Command("sleep", "30"))
	c.writeTimeout = 300 * time.Millisecond
	start := time.Now()
	err := c.Call(context.Background(), "x", map[string]string{"blob": strings.Repeat("a", 4<<20)}, nil)
	if err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("err=%v after %v", err, time.Since(start))
	}
	select {
	case <-c.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("the client was not retired after a stalled write")
	}
}

// When the read loop dies (a line over the limit) the client fails, so
// pending calls and subscriptions end instead of waiting on a dead stream.
func TestReadFailureFailsTheClient(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sleep")
	}
	c := bareClient(t, exec.Command("sleep", "30"))
	c.maxLineBytes = 1024
	go c.read(strings.NewReader(strings.Repeat("x", 4096) + "\n"))
	select {
	case <-c.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("a dead read loop left the client running")
	}
	if err := c.Err(); err == nil || errors.Is(err, ErrClosed) {
		t.Fatalf("err = %v", err)
	}
}

func TestClientReadLimitsAreIndependent(t *testing.T) {
	readerClient := func() *Client {
		reader, stdin := io.Pipe()
		c := newClient(&exec.Cmd{}, stdin, &tail{max: 256})
		t.Cleanup(func() {
			c.Close()
			_ = reader.Close()
		})
		return c
	}
	small, normal := readerClient(), readerClient()
	small.maxLineBytes = 1024
	message := `{"method":"notice","params":{"threadId":"thread-a","text":"` + strings.Repeat("x", 2048) + `"}}` + "\n"
	for _, c := range []*Client{small, normal} {
		sub, err := c.Subscribe("thread-a")
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		c.read(strings.NewReader(message))
		in, ok, _ := sub.Next()
		if c == small {
			if ok || c.Err() == nil {
				t.Fatal("small client did not reject an oversized line")
			}
		} else if !ok || in.Method != "notice" || c.Err() != nil {
			t.Fatal("one client's smaller bound affected a normal client's messages")
		}
	}
}
