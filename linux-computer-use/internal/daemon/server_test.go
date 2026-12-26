package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type stubDispatcher struct {
	mu    sync.Mutex
	calls []string
}

type stubCodedErr struct {
	code string
	msg  string
	hint string
}

func (e *stubCodedErr) Error() string     { return e.msg }
func (e *stubCodedErr) ErrorCode() string { return e.code }
func (e *stubCodedErr) ErrorHint() string { return e.hint }

func (d *stubDispatcher) Dispatch(_ context.Context, cmd string, args map[string]any) (any, error) {
	d.mu.Lock()
	d.calls = append(d.calls, cmd)
	d.mu.Unlock()

	switch cmd {
	case "ping":
		return map[string]any{"pong": true, "echo": args["n"]}, nil
	case "slow":
		time.Sleep(80 * time.Millisecond)
		return map[string]any{"done": true}, nil
	case "coded_err":
		return nil, &stubCodedErr{code: "action_unsupported", msg: "nope", hint: "use something else"}
	case "shutdown":
		return map[string]any{"shutting_down": true}, nil
	default:
		return nil, fmt.Errorf("unexpected %s", cmd)
	}
}

func sendReq(t *testing.T, conn net.Conn, id, cmd string, args map[string]any) Response {
	t.Helper()
	payload, err := json.Marshal(Request{ID: id, Cmd: cmd, Args: args})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	payload = append(payload, '\n')
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write request: %v", err)
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		t.Fatalf("unmarshal response %q: %v", string(line), err)
	}
	return resp
}

func waitForSocket(t *testing.T, sock string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(sock); err == nil {
			c, err := net.Dial("unix", sock)
			if err == nil {
				_ = c.Close()
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("socket %s did not become ready", sock)
}

func TestServerMultiClientAndShutdown(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "cu.sock")
	// Pre-create a stale file to verify stale socket cleanup.
	if err := os.WriteFile(sock, []byte("stale"), 0o644); err != nil {
		t.Fatalf("write stale file: %v", err)
	}

	disp := &stubDispatcher{}
	srv := NewServer(sock, 5*time.Second, disp, WithLogger(func(string, ...any) {}))

	done := make(chan error, 1)
	go func() {
		done <- srv.Run(context.Background())
	}()
	waitForSocket(t, sock)

	info, err := os.Stat(sock)
	if err != nil {
		t.Fatalf("stat socket: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("socket permissions = %o, want 0600", perm)
	}

	// Two concurrent clients must both be served without blocking each other.
	c1, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("dial c1: %v", err)
	}
	defer c1.Close()

	c2, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("dial c2: %v", err)
	}
	defer c2.Close()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		resp := sendReq(t, c1, "r1", "slow", nil)
		if !resp.OK || resp.ID != "r1" {
			t.Errorf("c1 resp = %+v", resp)
		}
	}()
	go func() {
		defer wg.Done()
		resp := sendReq(t, c2, "r2", "ping", map[string]any{"n": 42})
		if !resp.OK || resp.ID != "r2" {
			t.Errorf("c2 resp = %+v", resp)
		}
	}()
	wg.Wait()

	// Coded error propagation.
	errResp := sendReq(t, c2, "r3", "coded_err", nil)
	if errResp.OK || errResp.Error == nil || errResp.Error.Code != "action_unsupported" || errResp.Error.Hint != "use something else" {
		t.Fatalf("unexpected coded error response: %+v", errResp)
	}

	// Graceful shutdown command.
	shutResp := sendReq(t, c1, "r4", "shutdown", nil)
	if !shutResp.OK {
		t.Fatalf("shutdown resp = %+v", shutResp)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("server Run returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not exit after shutdown command")
	}
}

func TestServerIdleTimeout(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "idle.sock")
	disp := &stubDispatcher{}
	srv := NewServer(sock, 80*time.Millisecond, disp, WithLogger(func(string, ...any) {}))

	done := make(chan error, 1)
	go func() {
		done <- srv.Run(context.Background())
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("server Run returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		srv.Shutdown()
		t.Fatal("server did not exit on idle timeout")
	}
}
