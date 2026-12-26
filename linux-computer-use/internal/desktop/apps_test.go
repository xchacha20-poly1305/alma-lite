package desktop

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestScanAndResolveDesktopEntries(t *testing.T) {
	dir1 := t.TempDir()
	dir2 := t.TempDir()

	writeFile := func(dir, rel, content string) {
		t.Helper()
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}

	// Higher-precedence override in dir1.
	writeFile(dir1, "org.gnome.Calculator.desktop", `[Desktop Entry]
Type=Application
Name=Calculator Override
Exec=gnome-calculator %u
StartupWMClass=gnome-calculator
`)
	// Lower-precedence duplicate in dir2 should be ignored.
	writeFile(dir2, "org.gnome.Calculator.desktop", `[Desktop Entry]
Type=Application
Name=Calculator System
Exec=/usr/bin/gnome-calculator
`)
	// Subdirectory desktop ID should join with '-'.
	writeFile(dir2, "kde/dolphin.desktop", `[Desktop Entry]
Type=Application
Name=Dolphin
Exec=/usr/bin/dolphin --new-window %U
StartupWMClass=org.kde.dolphin
`)
	// Hidden entry should be skipped.
	writeFile(dir2, "hidden.desktop", `[Desktop Entry]
Type=Application
Name=Hidden App
Exec=/bin/true
Hidden=true
`)

	entries := Scan([]string{dir1, dir2})
	if len(entries) != 2 {
		t.Fatalf("len(entries) = %d, want 2 (%+v)", len(entries), entries)
	}

	// Exact ID (with .desktop suffix) resolves to higher-precedence dir1.
	e, ok := Resolve(entries, "org.gnome.Calculator.desktop")
	if !ok || e.Name != "Calculator Override" {
		t.Fatalf("Resolve(org.gnome.Calculator.desktop) = (%+v, %v)", e, ok)
	}

	// Leaf segment match.
	e, ok = Resolve(entries, "calculator")
	if !ok || e.ID != "org.gnome.Calculator" {
		t.Fatalf("Resolve(calculator) = (%+v, %v)", e, ok)
	}

	// StartupWMClass match.
	e, ok = Resolve(entries, "org.kde.dolphin")
	if !ok || e.ID != "kde-dolphin" || e.Name != "Dolphin" {
		t.Fatalf("Resolve(org.kde.dolphin) = (%+v, %v)", e, ok)
	}

	// Exec basename match.
	e, ok = Resolve(entries, "dolphin")
	if !ok || e.ID != "kde-dolphin" {
		t.Fatalf("Resolve(dolphin) = (%+v, %v)", e, ok)
	}
}

func TestParseExec(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{
			in:   `/usr/bin/firefox --new-window %u`,
			want: []string{"/usr/bin/firefox", "--new-window"},
		},
		{
			in:   `"/opt/My App/bin/app" --title="Hello \"World\"" %F --percent=100%%`,
			want: []string{"/opt/My App/bin/app", `--title=Hello "World"`, "--percent=100%"},
		},
		{
			in:   `env FOO=bar /usr/bin/code --reuse-window %U`,
			want: []string{"env", "FOO=bar", "/usr/bin/code", "--reuse-window"},
		},
	}

	for _, tc := range tests {
		got := ParseExec(tc.in)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ParseExec(%q) = %#v, want %#v", tc.in, got, tc.want)
		}
	}
}
