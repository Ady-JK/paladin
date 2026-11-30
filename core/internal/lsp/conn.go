// Package lsp is a small Language Server Protocol client: it starts
// installed language servers (never downloads one), tells them about
// files the agent changed and collects the diagnostics they publish, so
// write and edit can report compile and type errors right away.
//
// conn.go is the JSON-RPC 2.0 transport with LSP's Content-Length
// framing over a server's stdin/stdout.
package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

// maxMessage bounds one inbound message so a broken server cannot
// exhaust memory.
const maxMessage = 32 << 20

// maxDocBytes is the largest file sent to a language server.
const maxDocBytes = 1 << 20

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("lsp error %d: %s", e.Code, e.Message) }

// errClosed is returned once the connection is gone.
var errClosed = errors.New("lsp: connection closed")

// conn is one JSON-RPC session. onNotify receives server notifications;
// onRequest answers server requests (nil result means null).
type conn struct {
	w         io.Writer
	writing   chan struct{}
	mu        sync.Mutex
	nextID    int
	pending   map[int]chan message
	closed    chan struct{}
	closeOnce sync.Once
	workers   sync.WaitGroup // reader and writes admitted under mu before close
	onNotify  func(method string, params json.RawMessage)
	onRequest func(method string, params json.RawMessage) any
	// onStall runs when a write gave up because the server stopped reading
	// (the owner kills the process).
	onStall      func()
	writeTimeout time.Duration
}

const defaultWriteTimeout = 15 * time.Second

type connOptions struct {
	onNotify     func(string, json.RawMessage)
	onRequest    func(string, json.RawMessage) any
	onStall      func()
	writeTimeout time.Duration // zero uses the production write bound
}

func newConn(r io.Reader, w io.Writer, opts connOptions) *conn {
	timeout := opts.writeTimeout
	if timeout == 0 {
		timeout = defaultWriteTimeout
	}
	// A server may request a response immediately. Install every callback
	// and the per-connection timeout before its reader can send anything.
	c := &conn{w: w, writing: make(chan struct{}, 1), pending: map[int]chan message{}, closed: make(chan struct{}),
		onNotify: opts.onNotify, onRequest: opts.onRequest, onStall: opts.onStall, writeTimeout: timeout}
	c.workers.Add(1)
	go func() {
		defer c.workers.Done()
		c.readLoop(bufio.NewReaderSize(r, 64*1024))
	}()
	return c
}

// close marks the connection gone. Pending calls see c.closed; their
// response channels are never closed, so the read loop can never send
// into a closed one.
func (c *conn) close() {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		close(c.closed)
	})
}

// wait joins transport work after its owner has closed the process pipes.
// close seals write registration under mu; it cannot join from the reader
// itself or interrupt an arbitrary io.Reader/io.Writer supplied by a caller.
func (c *conn) wait() {
	<-c.closed
	c.workers.Wait()
}

func (c *conn) send(m message) error {
	return c.sendContext(context.Background(), m)
}

func (c *conn) sendContext(ctx context.Context, m message) error {
	m.JSONRPC = "2.0"
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	select {
	case <-c.closed:
		return errClosed
	default:
	}
	// Queued requests can leave before write admission without affecting the stream.
	// Notifications and server replies retain their independent write lifetime.
	select {
	case <-c.closed:
		return errClosed
	case <-ctx.Done():
		return ctx.Err()
	case c.writing <- struct{}{}:
	}
	defer func() { <-c.writing }()
	c.mu.Lock()
	select {
	case <-c.closed:
		c.mu.Unlock()
		return errClosed
	default:
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return err
	}
	c.workers.Add(1)
	c.mu.Unlock()
	frame := append([]byte(fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body))), body...)
	// Once admitted, a write keeps its existing completion bound: abandoning a
	// partial frame on caller cancellation would corrupt later messages. A peer
	// that stops reading is instead retired when the write bound expires.
	errc := make(chan error, 1)
	go func() {
		defer c.workers.Done()
		_, err := c.w.Write(frame)
		errc <- err
	}()
	timer := time.NewTimer(c.writeTimeout)
	defer timer.Stop()
	select {
	case err := <-errc:
		return err
	case <-timer.C:
		c.close()
		if c.onStall != nil {
			c.onStall()
		}
		return errors.New("language server is not reading its input")
	}
}

// call sends a request and waits for its response.
func (c *conn) call(ctx context.Context, method string, params, result any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan message, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()
	if err := c.sendContext(ctx, message{ID: json.RawMessage(strconv.Itoa(id)), Method: method, Params: raw}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.closed:
		return errClosed
	case resp := <-ch:
		if resp.Error != nil {
			return resp.Error
		}
		if result != nil && len(resp.Result) > 0 {
			return json.Unmarshal(resp.Result, result)
		}
		return nil
	}
}

// notify sends a notification.
func (c *conn) notify(method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.send(message{Method: method, Params: raw})
}

func (c *conn) readLoop(r *bufio.Reader) {
	defer c.close()
	for {
		body, err := readFrame(r)
		if err != nil {
			return
		}
		var m message
		if json.Unmarshal(body, &m) != nil {
			continue
		}
		switch {
		case m.Method != "" && len(m.ID) > 0:
			var result any
			if c.onRequest != nil {
				result = c.onRequest(m.Method, m.Params)
			}
			raw, _ := json.Marshal(result)
			_ = c.send(message{ID: m.ID, Result: raw})
		case m.Method != "":
			if c.onNotify != nil {
				c.onNotify(m.Method, m.Params)
			}
		case len(m.ID) > 0:
			id, err := strconv.Atoi(string(m.ID))
			if err != nil {
				continue
			}
			c.mu.Lock()
			ch := c.pending[id]
			delete(c.pending, id)
			c.mu.Unlock()
			// The buffer holds the one response a call waits for; a
			// duplicate from a broken server is dropped, not blocked on.
			if ch != nil {
				select {
				case ch <- m:
				default:
				}
			}
		}
	}
}

// readFrame reads one Content-Length framed message body.
func readFrame(r *bufio.Reader) ([]byte, error) {
	length := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		name, value, ok := strings.Cut(line, ":")
		if ok && strings.EqualFold(strings.TrimSpace(name), "Content-Length") {
			n, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil {
				return nil, fmt.Errorf("lsp: bad Content-Length %q", value)
			}
			length = n
		}
	}
	if length < 0 || length > maxMessage {
		return nil, fmt.Errorf("lsp: missing or oversized Content-Length %d", length)
	}
	body := make([]byte, length)
	_, err := io.ReadFull(r, body)
	return body, err
}
