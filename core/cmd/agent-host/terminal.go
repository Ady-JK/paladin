package main

// User terminals run with the user's normal OS permissions. They are
// separate from the agent's permission-gated shell tool and its transcript.
import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/creack/pty"
	"github.com/google/uuid"
)

// maxTerminalsPerSession keeps one session from using every terminal slot.
const maxTerminalsPerSession = 8

type terminalEvent struct {
	Event      string `json:"event"`
	SessionID  string `json:"sessionId"`
	TerminalID string `json:"terminalId"`
	Data       string `json:"data,omitempty"` // base64: PTY bytes are not necessarily UTF-8
	ExitCode   *int   `json:"exitCode,omitempty"`
}

type terminalProcess struct {
	sessionID string
	cmd       *exec.Cmd
	file      *os.File
	input     *terminalInput
}

type terminalHub struct {
	mu              sync.Mutex
	entries         map[string]*terminalProcess
	starting        map[string]int
	closeGeneration uint64

	emit     func(terminalEvent)
	startPTY func(*exec.Cmd, *pty.Winsize) (*os.File, error)
}

func newTerminalHub(emit func(terminalEvent)) *terminalHub {
	return &terminalHub{
		entries:  make(map[string]*terminalProcess),
		starting: make(map[string]int),
		emit:     emit,
		startPTY: pty.StartWithSize,
	}
}

func terminalShell() string {
	if shell := os.Getenv("SHELL"); filepath.IsAbs(shell) {
		if info, err := os.Stat(shell); err == nil && !info.IsDir() {
			return shell
		}
	}
	if runtime.GOOS == "windows" {
		return "cmd.exe"
	}
	if runtime.GOOS == "darwin" {
		return "/bin/zsh"
	}
	return "/bin/sh"
}

func terminalDir(dir string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", errors.New("terminal needs an absolute workspace folder")
	}
	info, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("terminal workspace is not a folder")
	}
	return dir, nil
}

func (h *terminalHub) start(sessionID, dir string, cols, rows uint16) (string, error) {
	if sessionID == "" {
		return "", errors.New("terminal needs a session")
	}
	var err error
	if dir, err = terminalDir(dir); err != nil {
		return "", err
	}
	if cols == 0 || rows == 0 || cols > 1000 || rows > 1000 {
		return "", errors.New("invalid terminal size")
	}
	if runtime.GOOS == "windows" {
		return "", errors.New("interactive terminal is not available on Windows")
	}
	h.mu.Lock()
	// In-flight spawns own slots until they fail or publish an entry.
	total := len(h.entries)
	for _, count := range h.starting {
		total += count
	}
	if total >= 32 {
		h.mu.Unlock()
		return "", errors.New("too many open terminals")
	}
	open := h.starting[sessionID]
	for _, entry := range h.entries {
		if entry.sessionID == sessionID {
			open++
		}
	}
	if open >= maxTerminalsPerSession {
		h.mu.Unlock()
		return "", errors.New("too many open terminals for this session")
	}
	h.starting[sessionID]++
	generation := h.closeGeneration
	h.mu.Unlock()
	cmd := exec.Command(terminalShell(), "-il")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
	file, err := h.startPTY(cmd, &pty.Winsize{Cols: cols, Rows: rows})
	var id string
	if err == nil {
		id = uuid.NewString()
	}
	h.mu.Lock()
	h.starting[sessionID]--
	if h.starting[sessionID] == 0 {
		delete(h.starting, sessionID)
	}
	if err != nil {
		h.mu.Unlock()
		return "", err
	}
	entry := &terminalProcess{sessionID: sessionID, cmd: cmd, file: file, input: newTerminalInput(file)}
	h.entries[id] = entry
	if h.closeGeneration != generation {
		// Apply closeAll's best-effort termination if it ran during spawn.
		_ = killTerminalProcess(cmd)
	}
	h.mu.Unlock()
	go h.readTerminal(id, entry)
	return id, nil
}

func (h *terminalHub) owned(sessionID, id string) (*terminalProcess, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	entry := h.entries[id]
	if entry == nil || entry.sessionID != sessionID {
		return nil, errors.New("terminal not found for this session")
	}
	return entry, nil
}

func (h *terminalHub) write(sessionID, id, data string) error {
	entry, err := h.owned(sessionID, id)
	if err != nil {
		return err
	}
	if len(data) > 64*1024 {
		return errors.New("terminal input is too large")
	}
	return entry.input.send(data)
}

func (h *terminalHub) resize(sessionID, id string, cols, rows uint16) error {
	entry, err := h.owned(sessionID, id)
	if err != nil {
		return err
	}
	if cols == 0 || rows == 0 || cols > 1000 || rows > 1000 {
		return errors.New("invalid terminal size")
	}
	return pty.Setsize(entry.file, &pty.Winsize{Cols: cols, Rows: rows})
}

func (h *terminalHub) close(sessionID, id string) error {
	entry, err := h.owned(sessionID, id)
	if err != nil {
		return err
	}
	return killTerminalProcess(entry.cmd)
}

func (h *terminalHub) closeAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closeGeneration++
	for _, entry := range h.entries {
		_ = killTerminalProcess(entry.cmd)
	}
}
