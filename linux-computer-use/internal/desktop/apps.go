package desktop

import (
	"bufio"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Entry represents a parsed XDG .desktop application entry.
type Entry struct {
	ID             string
	DesktopFile    string
	Name           string
	GenericName    string
	Exec           string
	Icon           string
	StartupWMClass string
	Type           string
	NoDisplay      bool
	Hidden         bool
}

// DefaultDirs returns standard XDG application directories in precedence order.
func DefaultDirs() []string {
	var raw []string

	home, _ := os.UserHomeDir()
	if dataHome := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); dataHome != "" {
		raw = append(raw, filepath.Join(dataHome, "applications"))
	} else if home != "" {
		raw = append(raw, filepath.Join(home, ".local", "share", "applications"))
	}

	if dataDirs := strings.TrimSpace(os.Getenv("XDG_DATA_DIRS")); dataDirs != "" {
		for _, dir := range filepath.SplitList(dataDirs) {
			if strings.TrimSpace(dir) != "" {
				raw = append(raw, filepath.Join(dir, "applications"))
			}
		}
	} else {
		raw = append(raw, "/usr/local/share/applications", "/usr/share/applications")
	}

	if home != "" {
		raw = append(raw, filepath.Join(home, ".local", "share", "flatpak", "exports", "share", "applications"))
	}
	raw = append(raw,
		"/var/lib/flatpak/exports/share/applications",
		"/var/lib/snapd/desktop/applications",
	)

	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, dir := range raw {
		cleaned := filepath.Clean(dir)
		if _, ok := seen[cleaned]; ok {
			continue
		}
		seen[cleaned] = struct{}{}
		out = append(out, cleaned)
	}
	return out
}

// Scan reads all .desktop application entries from dirs in precedence order.
// Earlier directories win when multiple directories contain the same desktop ID.
func Scan(dirs []string) []Entry {
	if len(dirs) == 0 {
		dirs = DefaultDirs()
	}
	seenIDs := make(map[string]struct{})
	var entries []Entry

	for _, root := range dirs {
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".desktop") {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return nil
			}
			id := strings.TrimSuffix(rel, ".desktop")
			id = strings.ReplaceAll(id, string(filepath.Separator), "-")
			key := strings.ToLower(id)
			if _, exists := seenIDs[key]; exists {
				return nil
			}
			entry, err := parseDesktopFile(path, id)
			if err != nil {
				return nil
			}
			if entry.Hidden {
				seenIDs[key] = struct{}{}
				return nil
			}
			if entry.Type != "" && !strings.EqualFold(entry.Type, "Application") {
				return nil
			}
			seenIDs[key] = struct{}{}
			entries = append(entries, entry)
			return nil
		})
	}

	return entries
}

func parseDesktopFile(path, id string) (Entry, error) {
	f, err := os.Open(path)
	if err != nil {
		return Entry{}, err
	}
	defer f.Close()

	entry := Entry{
		ID:          id,
		DesktopFile: path,
	}
	inDesktopEntry := false
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			if line == "[Desktop Entry]" {
				inDesktopEntry = true
				continue
			}
			if inDesktopEntry {
				break
			}
			continue
		}
		if !inDesktopEntry {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch k {
		case "Type":
			entry.Type = v
		case "Name":
			entry.Name = v
		case "GenericName":
			entry.GenericName = v
		case "Exec":
			entry.Exec = v
		case "Icon":
			entry.Icon = v
		case "StartupWMClass":
			entry.StartupWMClass = v
		case "NoDisplay":
			entry.NoDisplay = strings.EqualFold(v, "true")
		case "Hidden":
			entry.Hidden = strings.EqualFold(v, "true")
		}
	}
	if err := scanner.Err(); err != nil {
		return Entry{}, err
	}
	if entry.Name == "" {
		entry.Name = id
	}
	return entry, nil
}

// Resolve finds the best matching .desktop entry for query (desktop ID,
// bundle ID, StartupWMClass, display name, leaf segment, or exec basename).
func Resolve(entries []Entry, query string) (Entry, bool) {
	q := strings.TrimSpace(query)
	if q == "" {
		return Entry{}, false
	}
	qNoDesktop := stripDesktopSuffix(q)

	// 1. Exact ID match.
	for _, e := range entries {
		if strings.EqualFold(e.ID, qNoDesktop) {
			return e, true
		}
	}
	// 2. Exact StartupWMClass match.
	for _, e := range entries {
		if e.StartupWMClass != "" && strings.EqualFold(e.StartupWMClass, qNoDesktop) {
			return e, true
		}
	}
	// 3. Exact display Name match.
	for _, e := range entries {
		if strings.EqualFold(e.Name, q) || strings.EqualFold(e.Name, qNoDesktop) {
			return e, true
		}
	}
	// 4. Last dot-separated segment of reverse-DNS ID (when query has no dot).
	if !strings.Contains(qNoDesktop, ".") {
		for _, e := range entries {
			if strings.EqualFold(appIDLeaf(e.ID), qNoDesktop) {
				return e, true
			}
		}
	}
	// 5. Exec binary basename match.
	for _, e := range entries {
		argv := ParseExec(e.Exec)
		if len(argv) == 0 {
			continue
		}
		base := filepath.Base(argv[0])
		if strings.EqualFold(base, qNoDesktop) {
			return e, true
		}
	}
	return Entry{}, false
}

// ParseExec splits an XDG Exec= value into argv, unquoting arguments and
// removing XDG field codes (%f, %F, %u, %U, %i, %c, %k, etc.).
func ParseExec(execLine string) []string {
	var rawArgs []string
	var cur strings.Builder
	inToken := false
	inDouble := false
	inSingle := false

	for i := 0; i < len(execLine); i++ {
		ch := execLine[i]
		if inDouble {
			if ch == '\\' && i+1 < len(execLine) {
				next := execLine[i+1]
				if next == '"' || next == '`' || next == '$' || next == '\\' {
					cur.WriteByte(next)
					i++
					continue
				}
			}
			if ch == '"' {
				inDouble = false
				continue
			}
			cur.WriteByte(ch)
			continue
		}
		if inSingle {
			if ch == '\'' {
				inSingle = false
				continue
			}
			cur.WriteByte(ch)
			continue
		}
		switch ch {
		case ' ', '\t', '\r', '\n':
			if inToken {
				rawArgs = append(rawArgs, cur.String())
				cur.Reset()
				inToken = false
			}
		case '"':
			inDouble = true
			inToken = true
		case '\'':
			inSingle = true
			inToken = true
		case '\\':
			if i+1 < len(execLine) {
				i++
				cur.WriteByte(execLine[i])
				inToken = true
			}
		default:
			cur.WriteByte(ch)
			inToken = true
		}
	}
	if inToken {
		rawArgs = append(rawArgs, cur.String())
	}

	out := make([]string, 0, len(rawArgs))
	for _, arg := range rawArgs {
		cleaned := stripFieldCodes(arg)
		if cleaned != "" {
			out = append(out, cleaned)
		}
	}
	return out
}

func stripFieldCodes(arg string) string {
	if !strings.Contains(arg, "%") {
		return arg
	}
	var b strings.Builder
	b.Grow(len(arg))
	for i := 0; i < len(arg); i++ {
		if arg[i] == '%' && i+1 < len(arg) {
			next := arg[i+1]
			if next == '%' {
				b.WriteByte('%')
				i++
				continue
			}
			switch next {
			case 'f', 'F', 'u', 'U', 'd', 'D', 'n', 'N', 'i', 'c', 'k', 'v', 'm':
				i++
				continue
			}
		}
		b.WriteByte(arg[i])
	}
	return b.String()
}

// LaunchApp launches a Linux desktop app without blocking. It resolves query
// against XDG .desktop files and prefers gtk-launch, then gio launch, then
// direct Exec= execution. Never interpret an app identifier as a program path.
func LaunchApp(ctx context.Context, dirs []string, query string) (Entry, int, error) {
	if err := ctx.Err(); err != nil {
		return Entry{}, 0, err
	}
	entries := Scan(dirs)
	entry, found := Resolve(entries, query)

	if !found {
		return Entry{}, 0, fmt.Errorf("no desktop application matched %q", query)
	}
	var cmd *exec.Cmd
	switch {
	case entry.ID != "" && lookPathOK("gtk-launch"):
		cmd = exec.Command("gtk-launch", entry.ID)
	case entry.DesktopFile != "" && lookPathOK("gio"):
		cmd = exec.Command("gio", "launch", entry.DesktopFile)
	default:
		argv := ParseExec(entry.Exec)
		if len(argv) == 0 {
			return entry, 0, fmt.Errorf("desktop entry %q has empty Exec field", entry.ID)
		}
		cmd = exec.Command(argv[0], argv[1:]...)
	}

	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return entry, 0, fmt.Errorf("launch %q: %w", query, err)
	}
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
	}
	// Reap the launcher child asynchronously so we never leave zombies.
	go func() {
		_ = cmd.Wait()
	}()
	return entry, pid, nil
}

func lookPathOK(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func stripDesktopSuffix(s string) string {
	s = strings.TrimSpace(s)
	const suffix = ".desktop"
	if len(s) >= len(suffix) && strings.EqualFold(s[len(s)-len(suffix):], suffix) {
		return s[:len(s)-len(suffix)]
	}
	return s
}

func appIDLeaf(id string) string {
	id = stripDesktopSuffix(id)
	if idx := strings.LastIndex(id, "."); idx >= 0 && idx+1 < len(id) {
		return id[idx+1:]
	}
	return id
}
