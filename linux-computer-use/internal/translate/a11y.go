package translate

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const a11yCmdTimeout = 2 * time.Second

func (t *Translator) enableA11yOnce(ctx context.Context) {
	if !t.autoA11y {
		return
	}
	t.a11yOnce.Do(func() {
		enabled, known := t.a11yStatusGet(ctx)
		if !known || enabled {
			return
		}
		if err := t.a11yStatusSet(ctx, true); err != nil {
			fmt.Fprintf(os.Stderr, "Could not enable AT-SPI: %v\n", err)
		}
	})
}

// defaultGetA11yStatus queries the session D-Bus property
// org.a11y.Status.IsEnabled on org.a11y.Bus /org/a11y/bus.
// It returns (enabled, true) when the property could be read conclusively,
// or (false, false) when neither busctl nor gdbus is available / reachable.
func defaultGetA11yStatus(ctx context.Context) (bool, bool) {
	if enabled, ok := queryA11yBusctl(ctx); ok {
		return enabled, true
	}
	if enabled, ok := queryA11yGdbus(ctx); ok {
		return enabled, true
	}
	return false, false
}

// defaultSetA11yStatus sets org.a11y.Status.IsEnabled on the session D-Bus.
func defaultSetA11yStatus(ctx context.Context, enabled bool) error {
	val := "false"
	if enabled {
		val = "true"
	}

	var errs []string
	if path, err := exec.LookPath("busctl"); err == nil {
		cctx, cancel := context.WithTimeout(ctx, a11yCmdTimeout)
		out, runErr := exec.CommandContext(
			cctx, path, "--user", "set-property",
			"org.a11y.Bus", "/org/a11y/bus", "org.a11y.Status", "IsEnabled", "b", val,
		).CombinedOutput()
		cancel()
		if runErr == nil {
			return nil
		}
		errs = append(errs, fmt.Sprintf("busctl: %v (%s)", runErr, strings.TrimSpace(string(out))))
	}

	if path, err := exec.LookPath("gdbus"); err == nil {
		cctx, cancel := context.WithTimeout(ctx, a11yCmdTimeout)
		out, runErr := exec.CommandContext(
			cctx, path, "call", "--session",
			"--dest", "org.a11y.Bus",
			"--object-path", "/org/a11y/bus",
			"--method", "org.freedesktop.DBus.Properties.Set",
			"org.a11y.Status", "IsEnabled", "<"+val+">",
		).CombinedOutput()
		cancel()
		if runErr == nil {
			return nil
		}
		errs = append(errs, fmt.Sprintf("gdbus: %v (%s)", runErr, strings.TrimSpace(string(out))))
	}

	if len(errs) == 0 {
		return fmt.Errorf("neither busctl nor gdbus found in PATH")
	}
	return fmt.Errorf("%s", strings.Join(errs, "; "))
}

func queryA11yBusctl(ctx context.Context) (bool, bool) {
	path, err := exec.LookPath("busctl")
	if err != nil {
		return false, false
	}
	cctx, cancel := context.WithTimeout(ctx, a11yCmdTimeout)
	defer cancel()
	out, err := exec.CommandContext(
		cctx, path, "--user", "get-property",
		"org.a11y.Bus", "/org/a11y/bus", "org.a11y.Status", "IsEnabled",
	).Output()
	if err != nil {
		return false, false
	}
	return parseBusctlBool(string(out))
}

func queryA11yGdbus(ctx context.Context) (bool, bool) {
	path, err := exec.LookPath("gdbus")
	if err != nil {
		return false, false
	}
	cctx, cancel := context.WithTimeout(ctx, a11yCmdTimeout)
	defer cancel()
	out, err := exec.CommandContext(
		cctx, path, "call", "--session",
		"--dest", "org.a11y.Bus",
		"--object-path", "/org/a11y/bus",
		"--method", "org.freedesktop.DBus.Properties.Get",
		"org.a11y.Status", "IsEnabled",
	).Output()
	if err != nil {
		return false, false
	}
	return parseGdbusBool(string(out))
}

func parseBusctlBool(out string) (bool, bool) {
	fields := strings.Fields(strings.TrimSpace(out))
	if len(fields) == 2 && fields[0] == "b" {
		switch fields[1] {
		case "true":
			return true, true
		case "false":
			return false, true
		}
	}
	return false, false
}

func parseGdbusBool(out string) (bool, bool) {
	s := strings.TrimSpace(out)
	if strings.Contains(s, "<true>") {
		return true, true
	}
	if strings.Contains(s, "<false>") {
		return false, true
	}
	return false, false
}
