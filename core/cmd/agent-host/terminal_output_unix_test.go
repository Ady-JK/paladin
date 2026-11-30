//go:build unix

package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/creack/pty"
)

func TestTerminalDrainsBinaryOutputBeforeReportingNaturalExit(t *testing.T) {
	for _, exitCode := range []int{0, 7} {
		t.Run(fmt.Sprint(exitCode), func(t *testing.T) {
			dir := terminalFixture(t, fmt.Sprintf("printf 'A\\000\\377\\n'\nexit %d\n", exitCode))
			events := make(chan terminalEvent, 16)
			exited := make(chan struct{})
			hub := newTerminalHub(func(event terminalEvent) {
				events <- event
				if event.Event == "terminal/exit" {
					close(exited)
				}
			})
			// Capture the process during launch: a short-lived shell may already
			// have left the hub by the time start returns.
			var cmd *exec.Cmd
			var file *os.File
			startPTY := hub.startPTY
			hub.startPTY = func(command *exec.Cmd, size *pty.Winsize) (*os.File, error) {
				var err error
				cmd = command
				file, err = startPTY(command, size)
				return file, err
			}
			t.Cleanup(func() {
				hub.closeAll()
				if cmd == nil || cmd.Process == nil {
					return
				}
				_ = cmd.Process.Kill()
				if file != nil {
					_ = file.Close()
				}
				select {
				case <-exited:
				case <-time.After(5 * time.Second):
					t.Error("terminal output worker did not report exit during cleanup")
				}
			})
			id, err := hub.start("session", dir, 80, 24)
			if err != nil {
				t.Fatal(err)
			}
			var output []byte
			timer := time.NewTimer(5 * time.Second)
			defer timer.Stop()
			for {
				select {
				case event := <-events:
					if event.SessionID != "session" || event.TerminalID != id {
						t.Fatalf("output changed terminal ownership: %+v", event)
					}
					switch event.Event {
					case "terminal/data":
						data, err := base64.StdEncoding.DecodeString(event.Data)
						if err != nil {
							t.Fatal(err)
						}
						output = append(output, data...)
					case "terminal/exit":
						if event.ExitCode == nil || *event.ExitCode != exitCode {
							t.Fatalf("exit code changed: %+v", event)
						}
						if !bytes.Equal(output, []byte{'A', 0, 0xff, '\r', '\n'}) {
							t.Fatalf("exit arrived before complete PTY output: %q", output)
						}
						if cmd.ProcessState == nil || !cmd.ProcessState.Exited() || cmd.ProcessState.ExitCode() != exitCode {
							t.Fatalf("exit arrived before reaping: %v", cmd.ProcessState)
						}
						if _, err := hub.owned("session", id); err == nil {
							t.Fatal("exit arrived before removing the terminal from the hub")
						}
						waitTerminalPIDGone(t, cmd.Process.Pid)
						return
					default:
						t.Fatalf("unexpected terminal event: %+v", event)
					}
				case <-timer.C:
					t.Fatalf("terminal did not exit; output = %q", output)
				}
			}
		})
	}
}
