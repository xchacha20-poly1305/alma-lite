package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// Request matches Alma's Computer Use Unix-socket NDJSON wire request.
type Request struct {
	ID   string         `json:"id"`
	Cmd  string         `json:"cmd"`
	Args map[string]any `json:"args,omitempty"`
}

// ErrorPayload matches Alma's Computer Use NDJSON error payload.
type ErrorPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

// Response matches Alma's Computer Use NDJSON wire response.
type Response struct {
	ID    string        `json:"id"`
	OK    bool          `json:"ok"`
	Data  any           `json:"data,omitempty"`
	Error *ErrorPayload `json:"error,omitempty"`
}

// CodedError is implemented by errors that carry a structured Alma error code.
type CodedError interface {
	error
	ErrorCode() string
	ErrorHint() string
}

// Dispatcher handles a single Alma Computer Use command.
type Dispatcher interface {
	Dispatch(ctx context.Context, cmd string, args map[string]any) (any, error)
}

// Server serves concurrent multi-client NDJSON requests over a Unix domain socket.
type Server struct {
	socketPath  string
	idleTimeout time.Duration
	dispatcher  Dispatcher
	logf        func(format string, args ...any)

	mu           sync.Mutex
	listener     net.Listener
	shuttingDown bool
	shutdownCh   chan struct{}
	shutdownOnce sync.Once
	lastActivity atomic.Int64
	activeConns  sync.WaitGroup
}

// Option customizes a Server.
type Option func(*Server)

// WithLogger sets a diagnostic logger function (defaults to stderr).
func WithLogger(fn func(format string, args ...any)) Option {
	return func(s *Server) {
		if fn != nil {
			s.logf = fn
		}
	}
}

// NewServer creates a new Unix-socket NDJSON daemon server.
func NewServer(socketPath string, idleTimeout time.Duration, dispatcher Dispatcher, opts ...Option) *Server {
	s := &Server{
		socketPath:  socketPath,
		idleTimeout: idleTimeout,
		dispatcher:  dispatcher,
		logf: func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, "[alma-computer-use] "+format+"\n", args...)
		},
		shutdownCh: make(chan struct{}),
	}
	for _, opt := range opts {
		opt(s)
	}
	s.touchActivity()
	return s
}

// Run binds the Unix socket and serves clients until Shutdown is called, ctx is
// cancelled, or the idle timeout elapses.
func (s *Server) Run(ctx context.Context) error {
	if err := os.MkdirAll(filepath.Dir(s.socketPath), 0o700); err != nil {
		return fmt.Errorf("create socket directory: %w", err)
	}
	// Remove any stale socket file before binding.
	_ = os.Remove(s.socketPath)

	ln, err := net.Listen("unix", s.socketPath)
	if err != nil {
		return fmt.Errorf("listen unix %s: %w", s.socketPath, err)
	}
	if err := os.Chmod(s.socketPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(s.socketPath)
		return fmt.Errorf("chmod socket %s: %w", s.socketPath, err)
	}

	s.mu.Lock()
	s.listener = ln
	s.mu.Unlock()
	s.touchActivity()

	defer func() {
		_ = ln.Close()
		_ = os.Remove(s.socketPath)
	}()

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	// Coordinate context cancellation and explicit Shutdown().
	go func() {
		select {
		case <-runCtx.Done():
			s.Shutdown()
		case <-s.shutdownCh:
		}
	}()

	// Idle timer.
	if s.idleTimeout > 0 {
		go s.idleLoop(runCtx)
	}

	s.logf("listening on %s", s.socketPath)

	for {
		conn, err := ln.Accept()
		if err != nil {
			if s.isShuttingDown() || errors.Is(err, net.ErrClosed) {
				break
			}
			s.logf("accept error: %v", err)
			continue
		}
		s.activeConns.Add(1)
		go func(c net.Conn) {
			defer s.activeConns.Done()
			s.serveConn(runCtx, c)
		}(conn)
	}

	cancelRun()
	s.activeConns.Wait()
	return nil
}

// Shutdown stops accepting new connections and terminates Run gracefully.
func (s *Server) Shutdown() {
	s.shutdownOnce.Do(func() {
		s.mu.Lock()
		s.shuttingDown = true
		ln := s.listener
		s.mu.Unlock()
		close(s.shutdownCh)
		if ln != nil {
			_ = ln.Close()
		}
	})
}

func (s *Server) isShuttingDown() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shuttingDown
}

func (s *Server) touchActivity() {
	s.lastActivity.Store(time.Now().UnixNano())
}

func (s *Server) idleLoop(ctx context.Context) {
	checkEvery := min(s.idleTimeout/4, 5*time.Second)
	if checkEvery < 10*time.Millisecond {
		checkEvery = 10 * time.Millisecond
	}
	ticker := time.NewTicker(checkEvery)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-s.shutdownCh:
			return
		case <-ticker.C:
			last := time.Unix(0, s.lastActivity.Load())
			if time.Since(last) >= s.idleTimeout {
				s.logf("idle timeout (%s) reached; shutting down", s.idleTimeout)
				s.Shutdown()
				return
			}
		}
	}
}

func (s *Server) serveConn(ctx context.Context, conn net.Conn) {
	defer conn.Close()

	// Close the connection when shutdown is triggered so blocked reads unblock.
	connDone := make(chan struct{})
	defer close(connDone)
	go func() {
		select {
		case <-s.shutdownCh:
			_ = conn.SetReadDeadline(time.Now())
		case <-connDone:
		}
	}()

	var writeMu sync.Mutex
	writeResp := func(resp Response) error {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(resp); err != nil {
			fallback := []byte(`{"id":"?","ok":false,"error":{"code":"internal","message":"encode failure"}}` + "\n")
			writeMu.Lock()
			_, werr := conn.Write(fallback)
			writeMu.Unlock()
			return werr
		}
		writeMu.Lock()
		_, werr := conn.Write(buf.Bytes())
		writeMu.Unlock()
		return werr
	}

	reader := bufio.NewReaderSize(conn, 64*1024)
	for {
		line, err := reader.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			s.touchActivity()
			resp, shouldShutdown := s.handleLine(ctx, trimmed)
			if werr := writeResp(resp); werr != nil {
				return
			}
			if shouldShutdown {
				s.Shutdown()
				return
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) && !s.isShuttingDown() {
				s.logf("connection read error: %v", err)
			}
			return
		}
	}
}

func (s *Server) handleLine(ctx context.Context, line []byte) (Response, bool) {
	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		return Response{
			ID: "?",
			OK: false,
			Error: &ErrorPayload{
				Code:    "invalid_arg",
				Message: fmt.Sprintf("malformed JSON: %v", err),
			},
		}, false
	}

	data, err := s.dispatcher.Dispatch(ctx, req.Cmd, req.Args)
	if err != nil {
		var ce CodedError
		if errors.As(err, &ce) {
			return Response{
				ID: req.ID,
				OK: false,
				Error: &ErrorPayload{
					Code:    ce.ErrorCode(),
					Message: ce.Error(),
					Hint:    ce.ErrorHint(),
				},
			}, false
		}
		return Response{
			ID: req.ID,
			OK: false,
			Error: &ErrorPayload{
				Code:    "internal",
				Message: err.Error(),
			},
		}, false
	}

	return Response{
		ID:   req.ID,
		OK:   true,
		Data: data,
	}, req.Cmd == "shutdown"
}
