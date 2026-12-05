// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package jsonrpc2 is a minimal implementation of JSON-RPC 2.0 over a
// stream with LSP's base protocol framing (Content-Length headers).
//
// Incoming messages are passed to the handler in order, on the
// connection's read goroutine, so that a handler can update its state
// for notifications in order and capture the state a request starts
// with; it replies to a request, possibly later from another
// goroutine, by calling the [Replier]. Incoming $/cancelRequest
// notifications cancel the context of the request they name.
package jsonrpc2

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
	"sync/atomic"
	"time"
)

// Error codes.
const (
	ParseError       = -32700
	InvalidRequest   = -32600
	MethodNotFound   = -32601
	InvalidParams    = -32602
	InternalError    = -32603
	RequestCancelled = -32800 // LSP
	ContentModified  = -32801 // LSP
)

// An Error is a JSON-RPC error.
type Error struct {
	Code    int64           `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *Error) Error() string { return e.Message }

// Errorf returns an error with the specified code.
func Errorf(code int64, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// An ID is a request ID: a number or a string.
type ID struct {
	Num      int64
	Str      string
	IsString bool
}

func (id ID) String() string {
	if id.IsString {
		return strconv.Quote(id.Str)
	}
	return strconv.FormatInt(id.Num, 10)
}

func (id ID) MarshalJSON() ([]byte, error) {
	if id.IsString {
		return json.Marshal(id.Str)
	}
	return json.Marshal(id.Num)
}

func (id *ID) UnmarshalJSON(data []byte) error {
	*id = ID{}
	if len(data) > 0 && data[0] == '"' {
		id.IsString = true
		return json.Unmarshal(data, &id.Str)
	}
	return json.Unmarshal(data, &id.Num)
}

// A Request is an incoming request (ID non-nil) or notification.
type Request struct {
	ID     *ID
	Method string
	Params json.RawMessage
}

// IsNotification reports whether the request is a notification.
func (r *Request) IsNotification() bool { return r.ID == nil }

// A Replier replies to a request. It must be called exactly once for
// each request, and not for notifications. If err is a context
// cancellation error and the request was cancelled, the reply is a
// RequestCancelled error.
type Replier func(result any, err error)

// A Handler handles an incoming message. It is called on the read
// goroutine, in order of arrival.
type Handler func(ctx context.Context, req *Request, reply Replier)

// wire is the wire form of any message.
type wire struct {
	Version string           `json:"jsonrpc"`
	ID      *ID              `json:"id,omitempty"`
	Method  string           `json:"method,omitempty"`
	Params  json.RawMessage  `json:"params,omitempty"`
	Result  *json.RawMessage `json:"result,omitempty"`
	Error   *Error           `json:"error,omitempty"`
}

// A Conn is a JSON-RPC connection.
//
// Messages are written by a goroutine of their own, in the order they
// are sent, so that sending never waits for the peer to read: if both
// peers' read goroutines sent messages synchronously, each could wait
// for the other to read.
type Conn struct {
	r *bufio.Reader
	w io.Writer

	wmu    sync.Mutex
	wcond  *sync.Cond
	outq   [][]byte // messages to write
	wstop  bool     // the writer exits once outq is empty
	werr   error    // the first write error
	wdone  chan struct{}
	nextID atomic.Int64

	mu       sync.Mutex
	pending  map[int64]chan *wire          // outgoing calls awaiting a response
	incoming map[string]context.CancelFunc // incoming requests in progress, by ID
	canceled map[string]bool               // incoming requests canceled
	closed   bool
	done     chan struct{}
	err      error
}

// NewConn returns a connection reading from r and writing to w.
func NewConn(r io.Reader, w io.Writer) *Conn {
	c := &Conn{
		r:        bufio.NewReader(r),
		w:        w,
		wdone:    make(chan struct{}),
		pending:  make(map[int64]chan *wire),
		incoming: make(map[string]context.CancelFunc),
		canceled: make(map[string]bool),
		done:     make(chan struct{}),
	}
	c.wcond = sync.NewCond(&c.wmu)
	go c.writer()
	return c
}

// writer writes the queued messages.
func (c *Conn) writer() {
	defer close(c.wdone)
	c.wmu.Lock()
	defer c.wmu.Unlock()
	for {
		for len(c.outq) == 0 && !c.wstop {
			c.wcond.Wait()
		}
		if len(c.outq) == 0 {
			return
		}
		data := c.outq[0]
		c.outq[0] = nil
		c.outq = c.outq[1:]
		if c.werr != nil {
			continue // drop
		}
		c.wmu.Unlock()
		_, err := fmt.Fprintf(c.w, "Content-Length: %d\r\n\r\n%s", len(data), data)
		c.wmu.Lock()
		if err != nil && c.werr == nil {
			c.werr = err
		}
	}
}

// flushTimeout bounds the time Run waits, when it returns, for the
// queued messages to be written.
const flushTimeout = time.Second

// Done returns a channel closed when the connection's Run returns.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Run reads messages until the stream ends or ctx is done, passing
// requests and notifications to the handler. It returns nil at the
// end of the stream.
func (c *Conn) Run(ctx context.Context, handler Handler) error {
	defer func() {
		c.mu.Lock()
		c.closed = true
		for id, ch := range c.pending {
			close(ch)
			delete(c.pending, id)
		}
		for _, cancel := range c.incoming {
			cancel()
		}
		c.mu.Unlock()
		c.wmu.Lock()
		c.wstop = true
		c.wcond.Broadcast()
		c.wmu.Unlock()
		select {
		case <-c.wdone:
		case <-time.After(flushTimeout):
		}
		close(c.done)
	}()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err := readMessage(c.r)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		var msg wire
		if err := json.Unmarshal(data, &msg); err != nil {
			c.write(&wire{Error: Errorf(ParseError, "%v", err)})
			continue
		}
		switch {
		case msg.Method != "" && msg.ID == nil:
			if msg.Method == "$/cancelRequest" {
				var p struct {
					ID ID `json:"id"`
				}
				if json.Unmarshal(msg.Params, &p) == nil {
					c.cancel(p.ID)
				}
				continue
			}
			handler(ctx, &Request{Method: msg.Method, Params: msg.Params}, nil)
		case msg.Method != "":
			id := *msg.ID
			rctx, cancel := context.WithCancel(ctx)
			c.mu.Lock()
			c.incoming[id.String()] = cancel
			c.mu.Unlock()
			var once sync.Once
			reply := func(result any, err error) {
				once.Do(func() { c.reply(id, rctx, cancel, result, err) })
			}
			handler(rctx, &Request{ID: &id, Method: msg.Method, Params: msg.Params}, reply)
		case msg.ID != nil:
			// A response to an outgoing call.
			if msg.ID.IsString {
				continue
			}
			c.mu.Lock()
			ch := c.pending[msg.ID.Num]
			delete(c.pending, msg.ID.Num)
			c.mu.Unlock()
			if ch != nil {
				ch <- &msg
			}
		}
	}
}

func (c *Conn) cancel(id ID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cancel := c.incoming[id.String()]; cancel != nil {
		c.canceled[id.String()] = true
		cancel()
	}
}

func (c *Conn) reply(id ID, ctx context.Context, cancel context.CancelFunc, result any, err error) {
	c.mu.Lock()
	canceled := c.canceled[id.String()]
	delete(c.canceled, id.String())
	delete(c.incoming, id.String())
	c.mu.Unlock()
	cancel()

	msg := &wire{ID: &id}
	if err != nil {
		var rpcErr *Error
		switch {
		case errors.As(err, &rpcErr):
			msg.Error = rpcErr
		case canceled && (errors.Is(err, context.Canceled) || ctx.Err() != nil):
			msg.Error = Errorf(RequestCancelled, "request cancelled")
		default:
			msg.Error = Errorf(InternalError, "%v", err)
		}
	} else {
		data, err := json.Marshal(result)
		if err != nil {
			msg.Error = Errorf(InternalError, "cannot encode result: %v", err)
		} else {
			raw := json.RawMessage(data)
			msg.Result = &raw
		}
	}
	c.write(msg)
}

// Notify sends a notification.
func (c *Conn) Notify(method string, params any) error {
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.write(&wire{Method: method, Params: data})
}

// Call sends a request and waits for its response, decoding its
// result into result (if non-nil). If ctx is done first, it sends
// $/cancelRequest and returns ctx.Err().
func (c *Conn) Call(ctx context.Context, method string, params, result any) error {
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	id := c.nextID.Add(1)
	ch := make(chan *wire, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("connection closed")
	}
	c.pending[id] = ch
	c.mu.Unlock()
	if err := c.write(&wire{ID: &ID{Num: id}, Method: method, Params: data}); err != nil {
		return err
	}
	select {
	case msg, ok := <-ch:
		if !ok {
			return errors.New("connection closed")
		}
		if msg.Error != nil {
			return msg.Error
		}
		if result != nil && msg.Result != nil {
			return json.Unmarshal(*msg.Result, result)
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		c.Notify("$/cancelRequest", map[string]any{"id": id})
		return ctx.Err()
	}
}

// write queues a message for the writer. It reports an error if the
// message cannot be encoded, or if an earlier write failed.
func (c *Conn) write(msg *wire) error {
	msg.Version = "2.0"
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.werr != nil {
		return c.werr
	}
	if c.wstop {
		return errors.New("connection closed")
	}
	c.outq = append(c.outq, data)
	c.wcond.Broadcast()
	return nil
}

// readMessage reads one framed message.
func readMessage(r *bufio.Reader) ([]byte, error) {
	length := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			if line == "" && errors.Is(err, io.EOF) {
				return nil, io.EOF
			}
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			return nil, fmt.Errorf("invalid header line %q", line)
		}
		if strings.EqualFold(strings.TrimSpace(name), "Content-Length") {
			n, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || n < 0 {
				return nil, fmt.Errorf("invalid Content-Length %q", value)
			}
			length = n
		}
	}
	if length < 0 {
		return nil, errors.New("missing Content-Length header")
	}
	data := make([]byte, length)
	if _, err := io.ReadFull(r, data); err != nil {
		return nil, err
	}
	return data, nil
}
