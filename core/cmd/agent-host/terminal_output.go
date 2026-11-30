package main

import "encoding/base64"

// readTerminal owns PTY reads, descriptor closure and process reaping. Drain
// output before publishing exit, retaining direct delivery's backpressure.
// Closing the descriptor also releases the input worker's blocked write.
func (h *terminalHub) readTerminal(id string, entry *terminalProcess) {
	buffer := make([]byte, 16*1024)
	for {
		n, err := entry.file.Read(buffer)
		if n > 0 {
			h.emit(terminalEvent{Event: "terminal/data", SessionID: entry.sessionID, TerminalID: id, Data: base64.StdEncoding.EncodeToString(buffer[:n])})
		}
		if err != nil {
			break
		}
	}
	_ = entry.file.Close()
	err := entry.cmd.Wait()
	code := 0
	if err != nil {
		code = entry.cmd.ProcessState.ExitCode()
	}
	h.mu.Lock()
	delete(h.entries, id)
	h.mu.Unlock()
	h.emit(terminalEvent{Event: "terminal/exit", SessionID: entry.sessionID, TerminalID: id, ExitCode: &code})
}
