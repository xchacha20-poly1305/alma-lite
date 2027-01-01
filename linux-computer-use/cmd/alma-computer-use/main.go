package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/xchacha20-poly1305/alma-lite/linux-computer-use/internal/daemon"
	"github.com/xchacha20-poly1305/alma-lite/linux-computer-use/internal/mcpbridge"
	"github.com/xchacha20-poly1305/alma-lite/linux-computer-use/internal/translate"
)

// Version is overridden at build time via -ldflags "-X main.Version=...".
var Version = "0.1.0"

func main() {
	if len(os.Args) < 2 {
		printUsage(os.Stderr)
		os.Exit(2)
	}

	switch os.Args[1] {
	case "--version", "-version", "-v", "version":
		fmt.Printf("alma-computer-use %s\n", Version)
		return
	case "-h", "--help", "help":
		printUsage(os.Stdout)
		return
	case "daemon":
		if err := runDaemon(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "alma-computer-use: %v\n", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "alma-computer-use: unknown command %q\n", os.Args[1])
		printUsage(os.Stderr)
		os.Exit(2)
	}
}

func printUsage(w *os.File) {
	fmt.Fprintf(w, "Usage:\n")
	fmt.Fprintf(w, "  alma-computer-use daemon --socket <path> [--idle-seconds <N>]\n")
	fmt.Fprintf(w, "  alma-computer-use --version\n")
}

func runDaemon(args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	socketPath := fs.String("socket", "", "Unix domain socket path to listen on")
	idleSeconds := fs.Int("idle-seconds", 900, "Idle shutdown timeout in seconds (0 disables idle timeout)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*socketPath) == "" {
		return fmt.Errorf("--socket is required")
	}

	culBin, siblingDir, err := resolveComputerUseLinuxBinary()
	if err != nil {
		return err
	}

	childEnv := buildChildEnv(siblingDir)
	lensEnabled := childEnv["COMPUTER_USE_LINUX_INDICATOR"] != "0"

	bridge := mcpbridge.NewClient(mcpbridge.Config{
		Binary:        culBin,
		Args:          []string{"mcp"},
		Env:           childEnv,
		ClientName:    "Alma",
		ClientVersion: Version,
		Stderr:        os.Stderr,
	})
	defer bridge.Close()

	translator := translate.New(bridge, translate.Config{
		Version:     Version,
		LensEnabled: &lensEnabled,
		AutoA11y:    true,
	})

	var idleTimeout time.Duration
	if *idleSeconds > 0 {
		idleTimeout = time.Duration(*idleSeconds) * time.Second
	}
	srv := daemon.NewServer(*socketPath, idleTimeout, translator)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	return srv.Run(ctx)
}

func resolveComputerUseLinuxBinary() (binaryPath string, siblingDir string, err error) {
	if override := strings.TrimSpace(os.Getenv("COMPUTER_USE_LINUX_BIN")); override != "" {
		abs, absErr := filepath.Abs(override)
		if absErr == nil {
			override = abs
		}
		if info, statErr := os.Stat(override); statErr == nil && !info.IsDir() {
			return override, filepath.Dir(override), nil
		}
		return "", "", fmt.Errorf("COMPUTER_USE_LINUX_BIN=%q does not exist", override)
	}

	if exe, exeErr := os.Executable(); exeErr == nil {
		if resolved, evalErr := filepath.EvalSymlinks(exe); evalErr == nil {
			exe = resolved
		}
		dir := filepath.Dir(exe)
		candidate := filepath.Join(dir, "computer-use-linux")
		if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
			return candidate, dir, nil
		}
	}

	if found, lookErr := exec.LookPath("computer-use-linux"); lookErr == nil {
		return found, filepath.Dir(found), nil
	}

	return "", "", fmt.Errorf("computer-use-linux binary not found next to alma-computer-use or in PATH (set COMPUTER_USE_LINUX_BIN to override)")
}

func buildChildEnv(siblingDir string) map[string]string {
	env := make(map[string]string)

	// Wire sibling helpers if present and not already overridden in env.
	if os.Getenv("COMPUTER_USE_LINUX_COSMIC_HELPER") == "" && siblingDir != "" {
		cosmic := filepath.Join(siblingDir, "computer-use-linux-cosmic")
		if info, err := os.Stat(cosmic); err == nil && !info.IsDir() {
			env["COMPUTER_USE_LINUX_COSMIC_HELPER"] = cosmic
		}
	}
	if os.Getenv("COMPUTER_USE_LINUX_INDICATOR_BIN") == "" && siblingDir != "" {
		indicator := filepath.Join(siblingDir, "computer-use-linux-indicator")
		if info, err := os.Stat(indicator); err == nil && !info.IsDir() {
			env["COMPUTER_USE_LINUX_INDICATOR_BIN"] = indicator
		}
	}

	// Persist RemoteDesktop portal grants across sessions by default so KDE/GNOME
	// users are not re-prompted on every daemon restart.
	if os.Getenv("COMPUTER_USE_LINUX_PERSIST_REMOTE_DESKTOP") == "" {
		env["COMPUTER_USE_LINUX_PERSIST_REMOTE_DESKTOP"] = "1"
	}

	// Indicator overlay is enabled by default unless explicitly disabled.
	if val := os.Getenv("COMPUTER_USE_LINUX_INDICATOR"); val != "" {
		env["COMPUTER_USE_LINUX_INDICATOR"] = val
	} else {
		env["COMPUTER_USE_LINUX_INDICATOR"] = "1"
	}

	return env
}
