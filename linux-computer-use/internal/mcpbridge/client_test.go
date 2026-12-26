package mcpbridge

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// TestHelperProcess runs an isolated SDK server so tests can terminate it
// mid-call or observe the environment inherited by a replacement process.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_MCP_HELPER") != "1" {
		return
	}
	srv := server.NewMCPServer("test-cul", "0.1", server.WithToolCapabilities(false))
	srv.AddTool(mcp.NewTool("echo_env"), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultJSON(map[string]any{"indicator": os.Getenv("COMPUTER_USE_LINUX_INDICATOR"), "pid": os.Getpid()})
	})
	srv.AddTool(mcp.NewTool("with_image"), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultImage(`{"width":10,"height":20}`, "ZmFrZQ==", "image/jpeg"), nil
	})
	srv.AddTool(mcp.NewTool("sleep_slow"), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		time.Sleep(500 * time.Millisecond)
		return mcp.NewToolResultText("done"), nil
	})
	srv.AddTool(mcp.NewTool("crash_now"), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		os.Exit(42)
		return nil, nil
	})
	if err := server.ServeStdio(srv); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}

func newFakeClient(t *testing.T, extraEnv map[string]string) *Client {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	env := map[string]string{
		"GO_WANT_MCP_HELPER":           "1",
		"COMPUTER_USE_LINUX_INDICATOR": "1",
	}
	maps.Copy(env, extraEnv)
	c := NewClient(Config{
		Binary:        exe,
		Args:          []string{"-test.run=^TestHelperProcess$"},
		Env:           env,
		ClientName:    "Alma",
		ClientVersion: "1.2.3",
	})
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestClientCallToolAndImageParsing(t *testing.T) {
	c := newFakeClient(t, nil)
	ctx := context.Background()

	res, err := c.CallTool(ctx, "with_image", nil)
	if err != nil {
		t.Fatalf("CallTool with_image: %v", err)
	}
	img, mime, ok := FirstImage(res)
	if !ok || img != "ZmFrZQ==" || mime != "image/jpeg" {
		t.Fatalf("FirstImage = (%q, %q, %v), want (ZmFrZQ==, image/jpeg, true)", img, mime, ok)
	}
	payload, err := JSONPayload(res)
	if err != nil {
		t.Fatalf("JSONPayload: %v", err)
	}
	var dims struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	}
	if err := json.Unmarshal(payload, &dims); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if dims.Width != 10 || dims.Height != 20 {
		t.Fatalf("dims = %+v, want {10 20}", dims)
	}
}

func TestClientTimeout(t *testing.T) {
	c := newFakeClient(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()

	if _, err := c.CallTool(ctx, "sleep_slow", nil); err == nil {
		t.Fatal("expected timeout error, got nil")
	}
}

func TestClientCrashAutoRestart(t *testing.T) {
	c := newFakeClient(t, nil)
	ctx := context.Background()

	res1, err := c.CallTool(ctx, "echo_env", nil)
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	var out1 struct {
		PID int `json:"pid"`
	}
	raw1, _ := JSONPayload(res1)
	_ = json.Unmarshal(raw1, &out1)

	if _, err := c.CallTool(ctx, "crash_now", nil); err == nil {
		t.Fatal("expected error when child crashed")
	}

	res2, err := c.CallTool(ctx, "echo_env", nil)
	if err != nil {
		t.Fatalf("post-crash call should auto-restart: %v", err)
	}
	var out2 struct {
		PID int `json:"pid"`
	}
	raw2, _ := JSONPayload(res2)
	_ = json.Unmarshal(raw2, &out2)

	if out2.PID == 0 || out2.PID == out1.PID {
		t.Fatalf("expected new child PID after crash, got first=%d second=%d", out1.PID, out2.PID)
	}
}

func TestClientSetEnvAndRestart(t *testing.T) {
	c := newFakeClient(t, nil)
	ctx := context.Background()

	res1, err := c.CallTool(ctx, "echo_env", nil)
	if err != nil {
		t.Fatalf("call 1: %v", err)
	}
	var out1 struct {
		Indicator string `json:"indicator"`
		PID       int    `json:"pid"`
	}
	raw1, _ := JSONPayload(res1)
	_ = json.Unmarshal(raw1, &out1)
	if out1.Indicator != "1" {
		t.Fatalf("initial indicator = %q, want 1", out1.Indicator)
	}

	if err := c.SetEnvAndRestart(ctx, "COMPUTER_USE_LINUX_INDICATOR", "0"); err != nil {
		t.Fatalf("SetEnvAndRestart: %v", err)
	}

	res2, err := c.CallTool(ctx, "echo_env", nil)
	if err != nil {
		t.Fatalf("call 2: %v", err)
	}
	var out2 struct {
		Indicator string `json:"indicator"`
		PID       int    `json:"pid"`
	}
	raw2, _ := JSONPayload(res2)
	_ = json.Unmarshal(raw2, &out2)
	if out2.Indicator != "0" {
		t.Fatalf("updated indicator = %q, want 0", out2.Indicator)
	}
	if out2.PID == out1.PID {
		t.Fatalf("expected child restart with new PID, got same PID %d", out2.PID)
	}
}
