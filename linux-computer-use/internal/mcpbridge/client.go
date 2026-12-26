package mcpbridge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
)

// Config configures the persistent stdio MCP client for computer-use-linux.
type Config struct {
	Binary          string
	Args            []string
	Env             map[string]string
	ClientName      string
	ClientVersion   string
	ProtocolVersion string
	InitTimeout     time.Duration
	Stderr          io.Writer
}

// Client shares a single MCP session across Alma socket connections.
// Only session changes take the lock. The SDK multiplexes tool calls.
type Client struct {
	mu      sync.Mutex
	cfg     Config
	session *client.Client
	closed  bool
}

// NewClient creates a new MCP bridge client. The child process is started
// lazily on the first CallTool.
func NewClient(cfg Config) *Client {
	if len(cfg.Args) == 0 {
		cfg.Args = []string{"mcp"}
	}
	if cfg.ClientName == "" {
		cfg.ClientName = "Alma"
	}
	if cfg.ClientVersion == "" {
		cfg.ClientVersion = "0.1.0"
	}
	if cfg.ProtocolVersion == "" {
		cfg.ProtocolVersion = mcp.ProtocolVersion20250326
	}
	if cfg.InitTimeout <= 0 {
		cfg.InitTimeout = 10 * time.Second
	}
	if cfg.Stderr == nil {
		cfg.Stderr = os.Stderr
	}
	cfg.Env = maps.Clone(cfg.Env)
	if cfg.Env == nil {
		cfg.Env = make(map[string]string)
	}
	return &Client{cfg: cfg}
}

func (c *Client) connect(ctx context.Context) (*client.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, errors.New("MCP bridge client is closed")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.session != nil {
		return c.session, nil
	}
	if c.cfg.Binary == "" {
		return nil, errors.New("computer-use-linux binary path is not configured")
	}

	env := make([]string, 0, len(c.cfg.Env))
	for k, v := range c.cfg.Env {
		env = append(env, k+"="+v)
	}
	// The stdio transport owns the process. Only the handshake uses the
	// initiating request's deadline, so later callers can reuse the session.
	session, err := client.NewStdioMCPClientWithOptions(c.cfg.Binary, env, c.cfg.Args,
		transport.WithCommandStderrWriter(c.cfg.Stderr))
	if err != nil {
		return nil, fmt.Errorf("start %s: %w", c.cfg.Binary, err)
	}
	initCtx, cancel := context.WithTimeout(ctx, c.cfg.InitTimeout)
	defer cancel()
	_, err = session.Initialize(initCtx, mcp.InitializeRequest{Params: mcp.InitializeParams{
		ProtocolVersion: c.cfg.ProtocolVersion,
		ClientInfo:      mcp.Implementation{Name: c.cfg.ClientName, Version: c.cfg.ClientVersion},
	}})
	if err != nil {
		_ = session.Close()
		return nil, fmt.Errorf("initialize computer-use-linux: %w", err)
	}
	c.session = session
	return session, nil
}

func (c *Client) CallTool(ctx context.Context, name string, args map[string]any) (*mcp.CallToolResult, error) {
	session, err := c.connect(ctx)
	if err != nil {
		return nil, err
	}
	if args == nil {
		args = map[string]any{}
	}
	result, err := session.CallTool(ctx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{Name: name, Arguments: args},
	})
	if errors.Is(err, transport.ErrTransportClosed) || errors.Is(err, syscall.EPIPE) || errors.Is(err, os.ErrClosed) {
		// Reconnect on the next request. Replaying an action could double-click
		// or type twice if the process exited after delivering the input.
		c.mu.Lock()
		if c.session == session {
			_ = c.disconnectLocked()
		}
		c.mu.Unlock()
	}
	return result, err
}

func (c *Client) disconnectLocked() error {
	if c.session == nil {
		return nil
	}
	session := c.session
	c.session = nil
	return session.Close()
}

// SetEnvAndRestart applies changed settings on the next tool call.
func (c *Client) SetEnvAndRestart(ctx context.Context, key, value string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if old, ok := c.cfg.Env[key]; ok && old == value {
		return nil
	}
	c.cfg.Env[key] = value
	return c.disconnectLocked()
}

func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	return c.disconnectLocked()
}
