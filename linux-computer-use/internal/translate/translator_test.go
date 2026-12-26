package translate

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/xchacha20-poly1305/alma-lite/linux-computer-use/internal/desktop"
)

type recordedCall struct {
	Tool string
	Args map[string]any
}

type mockMCP struct {
	calls      []recordedCall
	envChanges []string
	handlers   map[string]func(args map[string]any) (*mcp.CallToolResult, error)
}

func newMockMCP() *mockMCP {
	return &mockMCP{
		handlers: make(map[string]func(args map[string]any) (*mcp.CallToolResult, error)),
	}
}

func (m *mockMCP) CallTool(_ context.Context, name string, args map[string]any) (*mcp.CallToolResult, error) {
	m.calls = append(m.calls, recordedCall{Tool: name, Args: cloneMap(args)})
	if fn, ok := m.handlers[name]; ok {
		return fn(args)
	}
	return nil, errors.New("unexpected tool call: " + name)
}

func (m *mockMCP) SetEnvAndRestart(_ context.Context, key, value string) error {
	m.envChanges = append(m.envChanges, key+"="+value)
	return nil
}

func jsonResult(v any, extraBlocks ...mcp.Content) *mcp.CallToolResult {
	b, _ := json.Marshal(v)
	blocks := append([]mcp.Content{}, extraBlocks...)
	blocks = append(blocks, mcp.NewTextContent(string(b)))
	return &mcp.CallToolResult{
		Content:              blocks,
		RawStructuredContent: b,
	}
}

func tinyPNG(t *testing.T, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: 120, G: 180, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestPermissionsAndGrant(t *testing.T) {
	mock := newMockMCP()
	mock.handlers["doctor"] = func(_ map[string]any) (*mcp.CallToolResult, error) {
		return jsonResult(map[string]any{
			"platform": map[string]any{
				"xdg_session_type":    "wayland",
				"xdg_current_desktop": "GNOME",
			},
			"windowing": map[string]any{
				"computer_use_linux_gnome_shell_extension": map[string]any{"ok": false, "detail": "not installed"},
			},
			"readiness": map[string]any{
				"can_build_accessibility_tree": true,
				"can_send_development_input":   true,
				"screenshot_capture_status":    "unverified",
				"recommended_next_step":        "Install GNOME extension",
				"blockers":                     []string{"gnome extension missing"},
				"warnings":                     []string{"screenshot unverified"},
			},
			"capabilities": map[string]any{
				"input":          []string{"portal", "ydotool"},
				"screenshot":     []string{"portal"},
				"window_control": []string{"gnome_introspect"},
			},
		}), nil
	}
	mock.handlers["setup_accessibility"] = func(_ map[string]any) (*mcp.CallToolResult, error) {
		return jsonResult(map[string]any{
			"after": map[string]any{
				"platform": map[string]any{
					"xdg_session_type":    "wayland",
					"xdg_current_desktop": "GNOME",
				},
				"windowing": map[string]any{
					"computer_use_linux_gnome_shell_extension": map[string]any{"ok": false, "detail": "missing"},
				},
				"readiness": map[string]any{
					"can_build_accessibility_tree": true,
				},
			},
			"message": "AT-SPI ready.",
		}), nil
	}
	mock.handlers["setup_window_targeting"] = func(_ map[string]any) (*mcp.CallToolResult, error) {
		return jsonResult(map[string]any{
			"extension_dir":         "/home/user/.local/share/gnome-shell/extensions/cul",
			"wrote_files":           true,
			"enable_command":        map[string]any{"ok": true, "detail": "enabled"},
			"requires_shell_reload": true,
			"message":               "Log out and back in.",
		}), nil
	}

	tr := New(mock, Config{
		Version:       "0.9.0",
		TempDir:       t.TempDir(),
		A11yStatusGet: func(context.Context) (bool, bool) { return true, true },
	})

	permsAny, err := tr.Dispatch(context.Background(), "permissions", nil)
	if err != nil {
		t.Fatalf("permissions: %v", err)
	}
	perms := permsAny.(map[string]any)
	if perms["accessibility"] != true || perms["screen_recording"] != true {
		t.Fatalf("unexpected permissions booleans: %+v", perms)
	}
	fg := perms["focus_guard"].(map[string]any)
	if fg["armed"] != true || fg["arm_failures"] != 0 {
		t.Fatalf("unexpected focus_guard: %+v", fg)
	}
	ld := perms["linux_doctor"].(map[string]any)
	if ld["session_type"] != "wayland" || ld["desktop"] != "GNOME" || ld["gnome_extension_needed"] != true {
		t.Fatalf("unexpected linux_doctor: %+v", ld)
	}

	grantAny, err := tr.Dispatch(context.Background(), "grant", nil)
	if err != nil {
		t.Fatalf("grant: %v", err)
	}
	grant := grantAny.(map[string]any)
	if grant["prompted"] != true || grant["accessibility"] != true || grant["requires_shell_reload"] != true {
		t.Fatalf("unexpected grant result: %+v", grant)
	}
	if _, ok := grant["window_targeting"]; !ok {
		t.Fatalf("expected window_targeting in grant result on GNOME Wayland")
	}
}

func TestGetAppStateRefStoreScreenshotScalingAndStaleRef(t *testing.T) {
	mock := newMockMCP()
	tmpDir := t.TempDir()
	pngB64 := tinyPNG(t, 40, 20)

	mock.handlers["list_windows"] = func(_ map[string]any) (*mcp.CallToolResult, error) {
		return jsonResult(map[string]any{
			"backend": "kwin",
			"windows": []map[string]any{
				{
					"window_id": 77,
					"title":     "Calculator",
					"app_id":    "org.gnome.Calculator",
					"pid":       4242,
					"focused":   true,
					"hidden":    false,
					"bounds":    map[string]any{"x": 100, "y": 50, "width": 80, "height": 40},
				},
			},
		}), nil
	}
	mock.handlers["get_app_state"] = func(args map[string]any) (*mcp.CallToolResult, error) {
		return jsonResult(map[string]any{
			"snapshot_id": "abcd1234-1",
			"window_context": map[string]any{
				"window_id": 77,
				"title":     "Calculator",
				"app_id":    "org.gnome.Calculator",
				"pid":       4242,
				"bounds":    map[string]any{"x": 100, "y": 50, "width": 80, "height": 40},
			},
			"screenshot": map[string]any{
				"mime_type":         "image/png",
				"width":             40,
				"height":            20,
				"coordinate_width":  80,
				"coordinate_height": 40,
				"scale":             0.5,
				"cropped_to_window": true,
			},
			"accessibility_tree": []map[string]any{
				{
					"index":      5,
					"depth":      1,
					"object_ref": ":1.42:/org/a11y/atspi/accessible/5",
					"role":       "push button",
					"name":       "Equals",
					"actions":    []string{"click"},
					"bounds":     map[string]any{"x": 10, "y": 20, "width": 30, "height": 15},
				},
			},
		}, mcp.NewImageContent(pngB64, "image/png")), nil
	}
	mock.handlers["click"] = func(args map[string]any) (*mcp.CallToolResult, error) {
		// When clicking by pixel, verify scaled coordinates + relative=true.
		if _, hasX := args["x"]; hasX {
			return jsonResult(map[string]any{
				"ok":      true,
				"action":  "click",
				"message": "clicked",
				"background": map[string]any{
					"requested": true,
					"used":      true,
					"route":     "kwin-pen",
				},
			}), nil
		}
		// Simulate stale snapshot_id on second ref click.
		if args["button"] == "middle" {
			return jsonResult(map[string]any{
				"ok":      false,
				"action":  "click",
				"message": `snapshot_id "abcd1234-1" is not the cached snapshot`,
			}), nil
		}
		return jsonResult(map[string]any{"ok": true, "action": "click", "message": "clicked ref"}), nil
	}

	tr := New(mock, Config{TempDir: tmpDir})
	stateAny, err := tr.Dispatch(context.Background(), "get_app_state", map[string]any{
		"bundle": "org.gnome.Calculator",
	})
	if err != nil {
		t.Fatalf("get_app_state: %v", err)
	}
	state := stateAny.(map[string]any)
	shot := state["screenshot"].(map[string]any)
	shotPath := shot["path"].(string)
	if !strings.HasSuffix(shotPath, ".jpg") {
		t.Fatalf("expected .jpg path, got %q", shotPath)
	}
	data, err := os.ReadFile(shotPath)
	if err != nil || len(data) < 2 || data[0] != 0xFF || data[1] != 0xD8 {
		t.Fatalf("expected valid JPEG written to %s (err=%v, len=%d)", shotPath, err, len(data))
	}
	if !strings.HasPrefix(shot["data_url"].(string), "data:image/jpeg;base64,") {
		t.Fatalf("expected JPEG data_url")
	}

	ref := state["elements"].([]map[string]any)[0]["ref"]
	// Click by ref -> should pass element_index=5 and snapshot_id="abcd1234-1".
	if _, err := tr.Dispatch(context.Background(), "click", map[string]any{"ref": ref}); err != nil {
		t.Fatalf("click: %v", err)
	}
	last := mock.calls[len(mock.calls)-1]
	if last.Tool != "click" || last.Args["element_index"] != uint32(5) || last.Args["snapshot_id"] != "abcd1234-1" {
		t.Fatalf("unexpected click ref call: %+v", last)
	}

	// Click by pixel in screenshot space (20, 10) with scale=0.5 -> (40, 20) with relative=true.
	if _, err := tr.Dispatch(context.Background(), "click", map[string]any{
		"x":           20.0,
		"y":           10.0,
		"pid":         4242,
		"coord_space": "screenshot",
	}); err != nil {
		t.Fatalf("click pixel: %v", err)
	}
	last = mock.calls[len(mock.calls)-1]
	if last.Args["x"] != 40 || last.Args["y"] != 20 || last.Args["relative"] != true {
		t.Fatalf("expected scaled (40,20) relative=true, got %+v", last.Args)
	}

	mock.handlers["drag"] = func(args map[string]any) (*mcp.CallToolResult, error) {
		return jsonResult(map[string]any{"ok": true}), nil
	}
	drag := map[string]any{"pid": 4242, "start_x": 1, "start_y": 2, "end_x": 3, "end_y": 4}
	if _, err := tr.Dispatch(t.Context(), "drag", drag); err != nil {
		t.Fatal(err)
	}
	got := mock.calls[len(mock.calls)-1].Args
	if got["start_x"] != 102 || got["start_y"] != 54 || got["end_x"] != 106 || got["end_y"] != 58 {
		t.Errorf("incorrect desktop drag: %v", got)
	}
	drag["pid"] = 9999
	if _, err := tr.Dispatch(t.Context(), "drag", drag); err == nil {
		t.Error("used a different app's screenshot")
	}

	// Stale snapshot error maps to ref_stale.
	_, err = tr.Dispatch(context.Background(), "click", map[string]any{"ref": ref, "button": "middle"})
	var cuErr *CUError
	if !errors.As(err, &cuErr) || cuErr.Code != "ref_stale" {
		t.Fatalf("expected ref_stale error, got %v", err)
	}
}

func TestBackgroundFirstForegroundFallbackAndCJKPasteFallback(t *testing.T) {
	mock := newMockMCP()
	attempt := 0
	mock.handlers["type_text"] = func(args map[string]any) (*mcp.CallToolResult, error) {
		attempt++
		if attempt == 1 {
			if args["delivery"] != "background" {
				t.Errorf("first attempt delivery = %v, want background", args["delivery"])
			}
			if args["paste_fallback"] != true {
				t.Errorf("expected paste_fallback=true for CJK text, got %v", args["paste_fallback"])
			}
			return jsonResult(map[string]any{
				"ok":      false,
				"action":  "type_text",
				"message": "no background route",
				"background": map[string]any{
					"requested":         true,
					"used":              false,
					"delivered":         false,
					"reason":            "no AT-SPI or terminal route",
					"retry_to_continue": true,
				},
			}), nil
		}
		if args["delivery"] != "focus" {
			t.Errorf("retry attempt delivery = %v, want focus", args["delivery"])
		}
		return jsonResult(map[string]any{
			"ok":      true,
			"action":  "type_text",
			"message": "typed focused",
		}), nil
	}

	tr := New(mock, Config{TempDir: t.TempDir()})
	resAny, err := tr.Dispatch(context.Background(), "type_text", map[string]any{
		"text":   "你好世界",
		"bundle": "org.kde.kate",
	})
	if err != nil {
		t.Fatalf("type_text: %v", err)
	}
	res := resAny.(map[string]any)
	if res["typed"] != true || res["length"] != 4 || res["focused_fallback"] != true {
		t.Fatalf("unexpected type_text result: %+v", res)
	}
	if !strings.Contains(res["delivery_note"].(string), "focused") {
		t.Fatalf("expected honest delivery_note, got %q", res["delivery_note"])
	}
	if attempt != 2 {
		t.Fatalf("expected 2 attempts (background + focus fallback), got %d", attempt)
	}
}

func TestNormalizeKeyChord(t *testing.T) {
	tests := map[string]string{
		"cmd+s":            "Super+s",
		"ctrl+shift+t":     "Ctrl+Shift+t",
		"opt+esc":          "Alt+Escape",
		"Control_L+a":      "Ctrl+a",
		"return":           "Return",
		"delete":           "BackSpace",
		"pageup":           "Page_Up",
		"Super_L+pagedown": "Super+Page_Down",
		"f12":              "F12",
	}
	for in, want := range tests {
		if got := NormalizeKeyChord(in); got != want {
			t.Errorf("NormalizeKeyChord(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSelectTextLensAndRemainingCommands(t *testing.T) {
	mock := newMockMCP()
	pngB64 := tinyPNG(t, 16, 16)

	mock.handlers["list_windows"] = func(_ map[string]any) (*mcp.CallToolResult, error) {
		return jsonResult(map[string]any{
			"backend": "kwin",
			"windows": []map[string]any{},
		}), nil
	}
	mock.handlers["list_apps"] = func(_ map[string]any) (*mcp.CallToolResult, error) {
		return jsonResult(map[string]any{"apps": []any{}, "accessible_apps": []any{}}), nil
	}
	mock.handlers["activate_window"] = func(_ map[string]any) (*mcp.CallToolResult, error) {
		return jsonResult(map[string]any{"ok": true, "backend": "kwin"}), nil
	}
	mock.handlers["screenshot"] = func(args map[string]any) (*mcp.CallToolResult, error) {
		return jsonResult(map[string]any{
			"mime_type": "image/png",
			"width":     16,
			"height":    16,
			"scale":     1.0,
		}, mcp.NewImageContent(pngB64, "image/png")), nil
	}
	mock.handlers["press_key"] = func(_ map[string]any) (*mcp.CallToolResult, error) {
		return jsonResult(map[string]any{"ok": true, "action": "press_key", "message": "ok"}), nil
	}
	mock.handlers["scroll"] = func(_ map[string]any) (*mcp.CallToolResult, error) {
		return jsonResult(map[string]any{"ok": true, "action": "scroll", "message": "ok"}), nil
	}
	mock.handlers["drag"] = func(_ map[string]any) (*mcp.CallToolResult, error) {
		return jsonResult(map[string]any{"ok": true, "action": "drag", "message": "ok"}), nil
	}

	launched := false
	tr := New(mock, Config{
		TempDir:     t.TempDir(),
		LaunchWait:  time.Millisecond,
		LaunchPolls: 1,
		LaunchApp: func(_ context.Context, _ []string, q string) (desktop.Entry, int, error) {
			launched = true
			return desktop.Entry{ID: q, Name: "Dolphin"}, 999, nil
		},
	})

	// select_text -> structured action_unsupported error with hint.
	_, err := tr.Dispatch(context.Background(), "select_text", map[string]any{"ref": "e1", "text": "abc"})
	var cuErr *CUError
	if !errors.As(err, &cuErr) || cuErr.Code != "action_unsupported" || !strings.Contains(cuErr.Hint, "set_value") {
		t.Fatalf("unexpected select_text error: %v", err)
	}

	// lens toggle off -> restarts MCP child with COMPUTER_USE_LINUX_INDICATOR=0.
	lensAny, err := tr.Dispatch(context.Background(), "lens", map[string]any{"enabled": false})
	if err != nil {
		t.Fatalf("lens off: %v", err)
	}
	if lensAny.(map[string]any)["enabled"] != false {
		t.Fatalf("lens off result = %+v", lensAny)
	}
	if len(mock.envChanges) != 1 || mock.envChanges[0] != "COMPUTER_USE_LINUX_INDICATOR=0" {
		t.Fatalf("unexpected envChanges: %+v", mock.envChanges)
	}

	// shot_display with inline: true returns base64 data.
	outPath := filepath.Join(t.TempDir(), "disp.jpg")
	shotAny, err := tr.Dispatch(context.Background(), "shot_display", map[string]any{
		"out":    outPath,
		"inline": true,
	})
	if err != nil {
		t.Fatalf("shot_display: %v", err)
	}
	shot := shotAny.(map[string]any)
	if shot["data"] == "" || shot["width"] != 16 || shot["height"] != 16 {
		t.Fatalf("unexpected shot_display result: %+v", shot)
	}

	// launch_app triggers LaunchApp when not running.
	if _, err := tr.Dispatch(context.Background(), "launch_app", map[string]any{"bundle": "org.kde.dolphin"}); err != nil {
		t.Fatalf("launch_app: %v", err)
	}
	if !launched {
		t.Fatal("expected LaunchApp to be invoked")
	}

	// raise, press_key, scroll, drag, ping, shutdown.
	if _, err := tr.Dispatch(context.Background(), "raise", map[string]any{"bundle": "org.kde.dolphin"}); err != nil {
		t.Fatalf("raise: %v", err)
	}
	if _, err := tr.Dispatch(context.Background(), "press_key", map[string]any{"key": "cmd+l", "bundle": "org.kde.dolphin"}); err != nil {
		t.Fatalf("press_key: %v", err)
	}
	if _, err := tr.Dispatch(context.Background(), "scroll", map[string]any{"direction": "down", "pages": 2, "bundle": "org.kde.dolphin"}); err != nil {
		t.Fatalf("scroll: %v", err)
	}
	if _, err := tr.Dispatch(context.Background(), "drag", map[string]any{"start_x": 1, "start_y": 2, "end_x": 3, "end_y": 4}); err != nil {
		t.Fatalf("drag: %v", err)
	}
	pingAny, err := tr.Dispatch(context.Background(), "ping", nil)
	if err != nil || pingAny.(map[string]any)["pong"] != true {
		t.Fatalf("ping: %v (%v)", pingAny, err)
	}
	if _, err := tr.Dispatch(context.Background(), "shutdown", nil); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

func TestKDEAtspiDisabledDetectedAndEnabledByGrant(t *testing.T) {
	mock := newMockMCP()
	mock.handlers["doctor"] = func(_ map[string]any) (*mcp.CallToolResult, error) {
		return jsonResult(map[string]any{
			"platform": map[string]any{
				"xdg_session_type":    "wayland",
				"xdg_current_desktop": "KDE",
			},
			"readiness": map[string]any{
				"can_build_accessibility_tree": true,
				"can_send_development_input":   true,
				"screenshot_capture_status":    "unverified",
				"recommended_next_step":        "Call screenshot or get_app_state to verify screenshot capture.",
				"blockers":                     []string{},
				"warnings":                     []string{},
			},
			"capabilities": map[string]any{
				"input":          []string{"portal"},
				"screenshot":     []string{"portal"},
				"window_control": []string{"kwin"},
			},
		}), nil
	}
	mock.handlers["setup_accessibility"] = func(_ map[string]any) (*mcp.CallToolResult, error) {
		return jsonResult(map[string]any{
			"after": map[string]any{
				"platform": map[string]any{
					"xdg_session_type":    "wayland",
					"xdg_current_desktop": "KDE",
				},
				"readiness": map[string]any{
					"can_build_accessibility_tree": true,
				},
			},
			"message": "AT-SPI bus responded.",
		}), nil
	}

	isEnabled := false
	setCalls := 0
	tr := New(mock, Config{
		Version: "0.9.0",
		TempDir: t.TempDir(),
		A11yStatusGet: func(context.Context) (bool, bool) {
			return isEnabled, true
		},
		A11yStatusSet: func(_ context.Context, enabled bool) error {
			setCalls++
			isEnabled = enabled
			return nil
		},
	})

	// 1. Before grant: doctor says can_build_accessibility_tree=true, but D-Bus IsEnabled=false.
	// permissions MUST report accessibility=false with an explicit blocker and next step.
	permsAny, err := tr.Dispatch(context.Background(), "permissions", nil)
	if err != nil {
		t.Fatalf("permissions before grant: %v", err)
	}
	perms := permsAny.(map[string]any)
	if perms["accessibility"] != false {
		t.Fatalf("expected accessibility=false when org.a11y.Status.IsEnabled=false, got %+v", perms)
	}
	ld := perms["linux_doctor"].(map[string]any)
	blockers := ld["blockers"].([]string)
	if len(blockers) == 0 || !strings.Contains(blockers[0], "IsEnabled") {
		t.Fatalf("expected IsEnabled blocker, got %+v", blockers)
	}
	if !strings.Contains(ld["recommended_next_step"].(string), "grant") {
		t.Fatalf("expected recommended_next_step to point to grant, got %q", ld["recommended_next_step"])
	}

	// 2. grant flips org.a11y.Status.IsEnabled=true and advises restarting apps.
	grantAny, err := tr.Dispatch(context.Background(), "grant", nil)
	if err != nil {
		t.Fatalf("grant: %v", err)
	}
	grant := grantAny.(map[string]any)
	if setCalls != 1 || !isEnabled {
		t.Fatalf("expected A11yStatusSet(true) called once, setCalls=%d isEnabled=%v", setCalls, isEnabled)
	}
	if grant["accessibility"] != true || grant["changed_accessibility"] != true || grant["requires_target_app_restart"] != true {
		t.Fatalf("unexpected grant result: %+v", grant)
	}
	if !strings.Contains(grant["message"].(string), "restart") {
		t.Fatalf("expected restart guidance in grant message, got %q", grant["message"])
	}

	// 3. After grant: permissions now reports accessibility=true with no IsEnabled blocker.
	permsAfterAny, err := tr.Dispatch(context.Background(), "permissions", nil)
	if err != nil {
		t.Fatalf("permissions after grant: %v", err)
	}
	permsAfter := permsAfterAny.(map[string]any)
	if permsAfter["accessibility"] != true {
		t.Fatalf("expected accessibility=true after grant, got %+v", permsAfter)
	}
	ldAfter := permsAfter["linux_doctor"].(map[string]any)
	if len(ldAfter["blockers"].([]string)) != 0 {
		t.Fatalf("expected empty blockers after grant, got %+v", ldAfter["blockers"])
	}
}

func TestParseA11yStatusParsers(t *testing.T) {
	if v, ok := parseBusctlBool("b true\n"); !ok || !v {
		t.Fatalf("parseBusctlBool true failed: %v %v", v, ok)
	}
	if v, ok := parseBusctlBool("b false"); !ok || v {
		t.Fatalf("parseBusctlBool false failed: %v %v", v, ok)
	}
	if _, ok := parseBusctlBool("unexpected"); ok {
		t.Fatal("parseBusctlBool should reject invalid output")
	}
	if v, ok := parseGdbusBool("(<true>,)\n"); !ok || !v {
		t.Fatalf("parseGdbusBool true failed: %v %v", v, ok)
	}
	if v, ok := parseGdbusBool("(<false>,)"); !ok || v {
		t.Fatalf("parseGdbusBool false failed: %v %v", v, ok)
	}
}

func TestNormalizeBundleIDAndDepthHandling(t *testing.T) {
	mock := newMockMCP()
	pngB64 := tinyPNG(t, 32, 24)

	mock.handlers["list_windows"] = func(_ map[string]any) (*mcp.CallToolResult, error) {
		return jsonResult(map[string]any{
			"backend": "gnome_shell_extension",
			"windows": []map[string]any{
				{
					"window_id": 201,
					"title":     "Calculator",
					"app_id":    "org.gnome.Calculator.desktop",
					"pid":       2939,
					"focused":   true,
					"hidden":    false,
					"bounds":    map[string]any{"x": 10, "y": 10, "width": 360, "height": 616},
				},
			},
		}), nil
	}
	mock.handlers["list_apps"] = func(_ map[string]any) (*mcp.CallToolResult, error) {
		return jsonResult(map[string]any{"apps": []any{}, "accessible_apps": []any{}}), nil
	}
	var lastGetAppStateArgs map[string]any
	mock.handlers["get_app_state"] = func(args map[string]any) (*mcp.CallToolResult, error) {
		lastGetAppStateArgs = cloneMap(args)
		return jsonResult(map[string]any{
			"snapshot_id": "snap-gnome-1",
			"window_context": map[string]any{
				"window_id": 201,
				"title":     "Calculator",
				"app_id":    "org.gnome.Calculator.desktop",
				"pid":       2939,
			},
			"accessibility_tree": []map[string]any{
				{
					"index":      13,
					"depth":      9,
					"object_ref": ":1.55:/org/a11y/atspi/accessible/13",
					"role":       "push button",
					"name":       "2",
					"actions":    []string{"click"},
				},
			},
		}), nil
	}
	shotCalls := 0
	mock.handlers["screenshot"] = func(args map[string]any) (*mcp.CallToolResult, error) {
		shotCalls++
		return jsonResult(map[string]any{
			"mime_type": "image/png",
			"width":     32,
			"height":    24,
			"scale":     1.0,
		}, mcp.NewImageContent(pngB64, "image/png")), nil
	}
	mock.handlers["click"] = func(args map[string]any) (*mcp.CallToolResult, error) {
		return jsonResult(map[string]any{"ok": true, "action": "click", "message": "clicked"}), nil
	}

	tr := New(mock, Config{TempDir: t.TempDir()})

	// 1. apps/list_apps strips .desktop even without local .desktop files.
	appsAny, err := tr.Dispatch(context.Background(), "list_apps", nil)
	if err != nil {
		t.Fatalf("list_apps: %v", err)
	}
	apps := appsAny.(map[string]any)["apps"].([]map[string]any)
	if len(apps) != 1 || apps[0]["bundle"] != "org.gnome.Calculator" {
		t.Fatalf("expected normalized bundle org.gnome.Calculator in list_apps, got %+v", apps)
	}

	// 2. get_app_state with omitted depth does NOT clamp max_depth (uses backend default 32),
	//    and normalizes window_context.app_id "org.gnome.Calculator.desktop" -> "org.gnome.Calculator".
	stateAny, err := tr.Dispatch(context.Background(), "get_app_state", map[string]any{
		"bundle":             "org.gnome.Calculator",
		"include_screenshot": false,
	})
	if err != nil {
		t.Fatalf("get_app_state: %v", err)
	}
	if _, hasMaxDepth := lastGetAppStateArgs["max_depth"]; hasMaxDepth {
		t.Fatalf("expected omitted depth to leave max_depth unset for backend default, got %+v", lastGetAppStateArgs)
	}
	appInfo := stateAny.(map[string]any)["app"].(map[string]any)
	if appInfo["bundle"] != "org.gnome.Calculator" {
		t.Fatalf("expected normalized app.bundle org.gnome.Calculator, got %+v", appInfo)
	}

	// 3. depth == 0 with include_screenshot uses screenshot tool and preserves cached ref.
	shotStateAny, err := tr.Dispatch(context.Background(), "get_app_state", map[string]any{
		"bundle":             "org.gnome.Calculator",
		"depth":              0,
		"include_screenshot": true,
	})
	if err != nil {
		t.Fatalf("get_app_state depth=0: %v", err)
	}
	if shotCalls != 1 {
		t.Fatalf("expected depth=0 screenshot-only fast path to call screenshot once, got %d", shotCalls)
	}
	if _, ok := shotStateAny.(map[string]any)["screenshot"]; !ok {
		t.Fatalf("expected screenshot in depth=0 response, got %+v", shotStateAny)
	}

	ref := stateAny.(map[string]any)["elements"].([]map[string]any)[0]["ref"]
	if _, err := tr.Dispatch(context.Background(), "click", map[string]any{"ref": ref}); err != nil {
		t.Fatalf("expected ref to survive depth=0 screenshot, got err: %v", err)
	}

	// 4. windows normalizes app.bundle too.
	winAny, err := tr.Dispatch(context.Background(), "windows", map[string]any{"pid": 2939})
	if err != nil {
		t.Fatalf("windows: %v", err)
	}
	if winAny.(map[string]any)["app"].(map[string]any)["bundle"] != "org.gnome.Calculator" {
		t.Fatalf("expected normalized bundle in windows, got %+v", winAny)
	}
}

func TestRefOwnershipAndExpiry(t *testing.T) {
	m := newMockMCP()
	tr := New(m, Config{})
	nodes := []culNode{{Index: 1}}
	a := tr.storeRefs("first", 1, 11, "alpha", nodes)[0]["ref"]
	for _, args := range []map[string]any{{"ref": a, "bundle": "beta"}, {"ref": a, "pid": 2}, {"ref": a, "window_id": 22}} {
		if _, err := tr.Dispatch(t.Context(), "click", args); err == nil {
			t.Error("accepted inconsistent target")
		}
	}
	b := tr.storeRefs("second", 2, 22, "beta", nodes)[0]["ref"]
	if a == b {
		t.Error("reused an old ref")
	}
	_, err := tr.Dispatch(t.Context(), "click", map[string]any{"ref": a})
	var cu *CUError
	if !errors.As(err, &cu) || cu.Code != "ref_stale" {
		t.Errorf("expected stale ref, got %v", err)
	}
	if len(m.calls) != 0 {
		t.Errorf("forwarded unsafe actions: %v", m.calls)
	}
}

func TestStateCannotLaunch(t *testing.T) {
	m := newMockMCP()
	tr := New(m, Config{LaunchApp: func(context.Context, []string, string) (desktop.Entry, int, error) {
		t.Fatal("state lookup launched an app")
		return desktop.Entry{}, 0, nil
	}})
	_, _ = tr.Dispatch(t.Context(), "get_app_state", map[string]any{"bundle": "alpha", "auto_launch": true})
	if _, _, err := desktop.LaunchApp(t.Context(), []string{t.TempDir()}, "/usr/bin/true"); err == nil {
		t.Fatal("accepted executable path")
	}
}
