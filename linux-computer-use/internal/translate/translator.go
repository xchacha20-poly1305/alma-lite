package translate

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"maps"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/xchacha20-poly1305/alma-lite/linux-computer-use/internal/desktop"
	"github.com/xchacha20-poly1305/alma-lite/linux-computer-use/internal/mcpbridge"
)

// MCPCaller is the minimal MCP bridge surface required by Translator.
type MCPCaller interface {
	CallTool(ctx context.Context, name string, args map[string]any) (*mcp.CallToolResult, error)
	SetEnvAndRestart(ctx context.Context, key, value string) error
}

// CUError is a structured Alma Computer Use protocol error.
type CUError struct {
	Code    string
	Message string
	Hint    string
}

func (e *CUError) Error() string     { return e.Message }
func (e *CUError) ErrorCode() string { return e.Code }
func (e *CUError) ErrorHint() string { return e.Hint }

func errInvalidArg(msg string) error {
	return &CUError{Code: "invalid_arg", Message: msg}
}

func errRefStale(ref, detail string) error {
	msg := fmt.Sprintf("Element %s is no longer valid (UI changed). Re-run `get_app_state`.", ref)
	if detail != "" {
		msg = detail
	}
	return &CUError{Code: "ref_stale", Message: msg}
}

func errAppNotFound(q string) error {
	return &CUError{Code: "app_not_found", Message: fmt.Sprintf("No running app matched %s.", q)}
}

// Config configures a Translator.
type Config struct {
	AutoA11y      bool
	Version       string
	DesktopDirs   []string
	LensEnabled   *bool
	LaunchApp     func(ctx context.Context, dirs []string, query string) (desktop.Entry, int, error)
	A11yStatusGet func(ctx context.Context) (enabled bool, known bool)
	A11yStatusSet func(ctx context.Context, enabled bool) error
	TempDir       string
	LaunchWait    time.Duration
	LaunchPolls   int
}

// RefEntry stores the mapping from an Alma element ref to a
// computer-use-linux AT-SPI node.
type RefEntry struct {
	Ref               string
	SnapshotID        string
	ElementIndex      uint32
	ElementIdentifier string
	PID               int
	WindowID          uint64
	AppID             string
	Role              string
	Name              string
	Actions           []string
	Bounds            *Bounds
}

// Bounds represents an element or window rectangle.
type Bounds struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// ShotMapping caches screenshot scaling and cropping metadata per target so
// coord_space="screenshot" coordinates translate cleanly to capture space.
type ShotMapping struct {
	Scale           float64
	WindowID        uint64
	PID             int
	AppID           string
	CroppedToWindow bool
	CropBounds      *culWindowBounds
	Width           int
	Height          int
	CoordWidth      int
	CoordHeight     int
}

// Translator translates Alma Computer Use Unix-socket daemon commands into
// computer-use-linux MCP tool calls.
type Translator struct {
	autoA11y      bool
	a11yOnce      sync.Once
	caller        MCPCaller
	version       string
	startedAt     time.Time
	desktopDirs   []string
	launchFn      func(ctx context.Context, dirs []string, query string) (desktop.Entry, int, error)
	a11yStatusGet func(ctx context.Context) (enabled bool, known bool)
	a11yStatusSet func(ctx context.Context, enabled bool) error
	tempDir       string
	launchWait    time.Duration
	launchPolls   int

	mu            sync.Mutex
	lensEnabled   bool
	refs          map[string]RefEntry
	lastShotByPID map[int]ShotMapping
	lastShotByApp map[string]ShotMapping
	lastShot      *ShotMapping
}

// New constructs a Translator backed by caller.
func New(caller MCPCaller, cfg Config) *Translator {
	ver := cfg.Version
	if ver == "" {
		ver = "0.1.0"
	}
	lensOn := true
	if cfg.LensEnabled != nil {
		lensOn = *cfg.LensEnabled
	} else if os.Getenv("COMPUTER_USE_LINUX_INDICATOR") == "0" {
		lensOn = false
	}
	launchFn := cfg.LaunchApp
	if launchFn == nil {
		launchFn = desktop.LaunchApp
	}
	a11yGet := cfg.A11yStatusGet
	if a11yGet == nil {
		a11yGet = defaultGetA11yStatus
	}
	a11ySet := cfg.A11yStatusSet
	if a11ySet == nil {
		a11ySet = defaultSetA11yStatus
	}
	tempDir := cfg.TempDir
	if tempDir == "" {
		tempDir = os.TempDir()
	}
	launchWait := cfg.LaunchWait
	if launchWait == 0 {
		launchWait = 200 * time.Millisecond
	}
	launchPolls := cfg.LaunchPolls
	if launchPolls == 0 {
		launchPolls = 6
	}
	return &Translator{
		autoA11y:      cfg.AutoA11y,
		caller:        caller,
		version:       ver,
		startedAt:     time.Now(),
		desktopDirs:   cfg.DesktopDirs,
		launchFn:      launchFn,
		a11yStatusGet: a11yGet,
		a11yStatusSet: a11ySet,
		tempDir:       tempDir,
		launchWait:    launchWait,
		launchPolls:   launchPolls,
		lensEnabled:   lensOn,
		refs:          make(map[string]RefEntry),
		lastShotByPID: make(map[int]ShotMapping),
		lastShotByApp: make(map[string]ShotMapping),
	}
}

// Dispatch executes one Alma daemon command and returns the JSON-serializable data payload.
func (t *Translator) Dispatch(ctx context.Context, cmd string, args map[string]any) (any, error) {
	if args == nil {
		args = map[string]any{}
	}
	// Enable the session flag before doctor or the first desktop operation.
	// Settings polls every 15s. Don't undo a subsequent manual disable on each poll.
	switch cmd {
	case "permissions", "apps", "list_apps", "launch_app", "windows", "snap", "get_app_state",
		"click", "perform_secondary_action", "drag", "type", "type_text", "press", "press_key",
		"set_value", "scroll", "raise":
		t.enableA11yOnce(ctx)
	}

	switch cmd {
	case "ping":
		return t.handlePing(), nil
	case "permissions":
		return t.handlePermissions(ctx)
	case "grant":
		return t.handleGrant(ctx)
	case "apps", "list_apps":
		return t.handleApps(ctx)
	case "launch_app":
		return t.handleLaunchApp(ctx, args)
	case "windows":
		return t.handleWindows(ctx, args)
	case "snap":
		return t.handleSnap(ctx, args)
	case "get_app_state":
		return t.handleGetAppState(ctx, args)
	case "click":
		return t.handleClick(ctx, args)
	case "perform_secondary_action":
		return t.handlePerformSecondaryAction(ctx, args)
	case "drag":
		return t.handleDrag(ctx, args)
	case "type":
		return t.handleType(ctx, args)
	case "type_text":
		return t.handleTypeText(ctx, args)
	case "press":
		return t.handlePress(ctx, args)
	case "press_key":
		return t.handlePressKey(ctx, args)
	case "set_value":
		return t.handleSetValue(ctx, args)
	case "select_text":
		return nil, &CUError{
			Code:    "action_unsupported",
			Message: "select_text is not supported on Linux (AT-SPI does not expose arbitrary text-range selection in computer-use-linux).",
			Hint:    "Use set_value to replace the field value directly, or use press_key with \"ctrl+a\" followed by type_text.",
		}
	case "scroll":
		return t.handleScroll(ctx, args)
	case "raise":
		return t.handleRaise(ctx, args)
	case "shot":
		return t.handleShot(ctx, args, false)
	case "shot_display":
		return t.handleShot(ctx, args, true)
	case "lens":
		return t.handleLens(ctx, args)
	case "shutdown":
		return map[string]any{"shutting_down": true}, nil
	default:
		return nil, &CUError{
			Code:    "action_unsupported",
			Message: fmt.Sprintf("unknown or unsupported command %q on Linux", cmd),
		}
	}
}

func (t *Translator) handlePing() map[string]any {
	return map[string]any{
		"pong":     true,
		"version":  t.version,
		"uptime_s": int(time.Since(t.startedAt).Seconds()),
		"backend":  "computer-use-linux",
	}
}

// --- computer-use-linux wire types ---

type culCheck struct {
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

type culDoctorReport struct {
	Platform struct {
		OS                string  `json:"os"`
		Arch              string  `json:"arch"`
		DesktopSession    *string `json:"desktop_session"`
		XDGSessionType    *string `json:"xdg_session_type"`
		XDGCurrentDesktop *string `json:"xdg_current_desktop"`
	} `json:"platform"`
	Windowing struct {
		GnomeShellExtension culCheck `json:"computer_use_linux_gnome_shell_extension"`
		CanListWindows      bool     `json:"can_list_windows"`
		CanFocusWindows     bool     `json:"can_focus_windows"`
	} `json:"windowing"`
	Readiness struct {
		CanBuildAccessibilityTree bool     `json:"can_build_accessibility_tree"`
		CanQueryWindows           bool     `json:"can_query_windows"`
		CanFocusApps              bool     `json:"can_focus_apps"`
		CanFocusWindows           bool     `json:"can_focus_windows"`
		CanSendDevelopmentInput   bool     `json:"can_send_development_input"`
		CanCaptureScreenshots     bool     `json:"can_capture_screenshots"`
		ScreenshotCaptureStatus   string   `json:"screenshot_capture_status"`
		RecommendedNextStep       string   `json:"recommended_next_step"`
		Blockers                  []string `json:"blockers"`
		Warnings                  []string `json:"warnings"`
	} `json:"readiness"`
	Capabilities struct {
		Input         []string `json:"input"`
		Screenshot    []string `json:"screenshot"`
		WindowControl []string `json:"window_control"`
		Accessibility []string `json:"accessibility"`
	} `json:"capabilities"`
}

type culSetupReport struct {
	After                 culDoctorReport `json:"after"`
	ChangedAccessibility  bool            `json:"changed_accessibility"`
	RequiresTargetRestart bool            `json:"requires_target_app_restart"`
	Message               string          `json:"message"`
	AccessibilityCommand  culCheck        `json:"accessibility_command"`
}

type culWindowTargetingSetupReport struct {
	ExtensionDir        string   `json:"extension_dir"`
	WroteFiles          bool     `json:"wrote_files"`
	EnableCommand       culCheck `json:"enable_command"`
	RequiresShellReload bool     `json:"requires_shell_reload"`
	Message             string   `json:"message"`
}

type culWindowBounds struct {
	X      *int `json:"x"`
	Y      *int `json:"y"`
	Width  int  `json:"width"`
	Height int  `json:"height"`
}

type culWindowInfo struct {
	WindowID uint64           `json:"window_id"`
	Title    *string          `json:"title"`
	AppID    *string          `json:"app_id"`
	WMClass  *string          `json:"wm_class"`
	PID      *int             `json:"pid"`
	Bounds   *culWindowBounds `json:"bounds"`
	Focused  bool             `json:"focused"`
	Hidden   bool             `json:"hidden"`
	Backend  string           `json:"backend"`
}

type culListWindowsOutput struct {
	Backend         string          `json:"backend"`
	Windows         []culWindowInfo `json:"windows"`
	Error           *string         `json:"error"`
	PermissionsHint *string         `json:"permissions_hint"`
}

type culListAppsOutput struct {
	Apps []struct {
		Name    string `json:"name"`
		PID     int    `json:"pid"`
		Command string `json:"command"`
	} `json:"apps"`
	AccessibleApps []struct {
		ObjectRef string  `json:"object_ref"`
		Name      *string `json:"name"`
		PID       *int    `json:"pid"`
		Role      string  `json:"role"`
	} `json:"accessible_apps"`
}

type culNodeBounds struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

type culNodeValue struct {
	Current float64 `json:"current"`
	Text    *string `json:"text"`
}

type culNodeText struct {
	Content *string `json:"content"`
}

type culNodeActions []string

func (a *culNodeActions) UnmarshalJSON(data []byte) error {
	var strs []string
	if err := json.Unmarshal(data, &strs); err == nil {
		*a = strs
		return nil
	}
	var objs []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(data, &objs); err == nil {
		out := make([]string, 0, len(objs))
		for _, o := range objs {
			if o.Name != "" {
				out = append(out, o.Name)
			}
		}
		*a = out
		return nil
	}
	return nil
}

type culNode struct {
	Index                uint32         `json:"index"`
	ParentIndex          *uint32        `json:"parent_index"`
	Depth                uint32         `json:"depth"`
	ObjectRef            string         `json:"object_ref"`
	Role                 string         `json:"role"`
	Name                 *string        `json:"name"`
	Description          *string        `json:"description"`
	Bounds               *culNodeBounds `json:"bounds"`
	States               []string       `json:"states"`
	Actions              culNodeActions `json:"actions"`
	Value                *culNodeValue  `json:"value"`
	Text                 *culNodeText   `json:"text"`
	SupportsEditableText bool           `json:"supports_editable_text"`
}

type culScreenshotSummary struct {
	MimeType         string  `json:"mime_type"`
	Source           string  `json:"source"`
	Width            int     `json:"width"`
	Height           int     `json:"height"`
	CoordinateWidth  int     `json:"coordinate_width"`
	CoordinateHeight int     `json:"coordinate_height"`
	Scale            float64 `json:"scale"`
	CroppedToWindow  *bool   `json:"cropped_to_window"`
	WindowTitle      *string `json:"window_title"`
	FilePath         *string `json:"file_path"`
}

type culGetAppStateOutput struct {
	AppNameOrBundle   *string               `json:"app_name_or_bundle_identifier"`
	WindowContext     *culWindowInfo        `json:"window_context"`
	WindowError       *string               `json:"window_error"`
	Backend           string                `json:"backend"`
	Screenshot        *culScreenshotSummary `json:"screenshot"`
	ScreenshotError   *string               `json:"screenshot_error"`
	SnapshotID        *string               `json:"snapshot_id"`
	AccessibilityTree []culNode             `json:"accessibility_tree"`
	AccessibilityErr  *string               `json:"accessibility_error"`
	Readiness         struct {
		RecommendedNextStep string   `json:"recommended_next_step"`
		Blockers            []string `json:"blockers"`
		Warnings            []string `json:"warnings"`
	} `json:"readiness"`
	Message string `json:"message"`
}

type culBackgroundReport struct {
	Requested       bool    `json:"requested"`
	Used            bool    `json:"used"`
	Route           *string `json:"route"`
	Delivered       *bool   `json:"delivered"`
	Reason          *string `json:"reason"`
	RetryToContinue *bool   `json:"retry_to_continue"`
}

type culActionToolOutput struct {
	OK          bool                 `json:"ok"`
	Implemented bool                 `json:"implemented"`
	Action      string               `json:"action"`
	Message     string               `json:"message"`
	Verified    *bool                `json:"verified"`
	Background  *culBackgroundReport `json:"background"`
}

type culActivateWindowOutput struct {
	OK      bool    `json:"ok"`
	Backend string  `json:"backend"`
	Error   *string `json:"error"`
	Message *string `json:"message"`
}

// --- Command Handlers ---

func (t *Translator) handlePermissions(ctx context.Context) (map[string]any, error) {
	res, err := t.caller.CallTool(ctx, "doctor", map[string]any{})
	if err != nil {
		return nil, err
	}
	var doc culDoctorReport
	if err := decodeToolJSON(res, &doc); err != nil {
		return nil, fmt.Errorf("parse doctor response: %w", err)
	}

	sessionType := derefOr(doc.Platform.XDGSessionType, "unknown")
	desktopName := derefOr(doc.Platform.XDGCurrentDesktop, derefOr(doc.Platform.DesktopSession, "unknown"))
	gnomeExtNeeded := isGnomeWayland(desktopName, sessionType) && !doc.Windowing.GnomeShellExtension.OK

	accessibility := doc.Readiness.CanBuildAccessibilityTree
	blockers := append([]string(nil), doc.Readiness.Blockers...)
	recommendedNextStep := doc.Readiness.RecommendedNextStep

	// On KDE Plasma (and other non-GNOME desktops), the AT-SPI bus responds even
	// when org.a11y.Status.IsEnabled is false, causing Qt/KDE apps to omit their
	// accessibility tree while computer-use-linux doctor reports ready.
	if a11yEnabled, a11yKnown := t.a11yStatusGet(ctx); a11yKnown && !a11yEnabled {
		accessibility = false
		blockers = append(blockers, "AT-SPI session property org.a11y.Status IsEnabled is false (Qt/KDE apps will not expose an accessibility tree until enabled).")
		recommendedNextStep = "Run `alma cu grant` (or click Setup desktop in Settings -> Computer Use) to set org.a11y.Status IsEnabled=true, then restart already-open apps if their tree stays empty."
	}

	screenRecording := doc.Readiness.ScreenshotCaptureStatus != "unavailable" && doc.Readiness.CanSendDevelopmentInput

	return map[string]any{
		"accessibility":    accessibility,
		"screen_recording": screenRecording,
		"focus_guard": map[string]any{
			"armed":        true,
			"arm_failures": 0,
		},
		"linux_doctor": map[string]any{
			"session_type":           sessionType,
			"desktop":                desktopName,
			"blockers":               nonNilStrings(blockers),
			"warnings":               nonNilStrings(doc.Readiness.Warnings),
			"recommended_next_step":  recommendedNextStep,
			"input_backends":         nonNilStrings(doc.Capabilities.Input),
			"screenshot_backends":    nonNilStrings(doc.Capabilities.Screenshot),
			"window_backends":        nonNilStrings(doc.Capabilities.WindowControl),
			"gnome_extension_needed": gnomeExtNeeded,
		},
	}, nil
}

func (t *Translator) handleGrant(ctx context.Context) (map[string]any, error) {
	res, err := t.caller.CallTool(ctx, "setup_accessibility", map[string]any{})
	if err != nil {
		return nil, err
	}
	var setup culSetupReport
	if err := decodeToolJSON(res, &setup); err != nil {
		return nil, fmt.Errorf("parse setup_accessibility response: %w", err)
	}

	accessibility := setup.After.Readiness.CanBuildAccessibilityTree
	message := strings.TrimSpace(setup.Message)

	out := map[string]any{
		"prompted":      true,
		"accessibility": accessibility,
		"message":       message,
	}

	// Ensure org.a11y.Status.IsEnabled is actually true on D-Bus (KDE Plasma
	// leaves it false by default and computer-use-linux setup_accessibility may
	// not flip it when the bus already responds).
	if a11yEnabled, a11yKnown := t.a11yStatusGet(ctx); a11yKnown && !a11yEnabled {
		if setErr := t.a11yStatusSet(ctx, true); setErr != nil {
			accessibility = false
			out["accessibility"] = false
			note := fmt.Sprintf("Failed to enable org.a11y.Status IsEnabled=true on session D-Bus: %v", setErr)
			if message != "" {
				message += " " + note
			} else {
				message = note
			}
			out["message"] = message
		} else {
			afterEnabled, afterKnown := t.a11yStatusGet(ctx)
			if afterKnown && !afterEnabled {
				accessibility = false
				out["accessibility"] = false
				note := "Attempted to set org.a11y.Status IsEnabled=true on session D-Bus, but it still reads false."
				if message != "" {
					message += " " + note
				} else {
					message = note
				}
				out["message"] = message
			} else {
				out["accessibility"] = accessibility
				out["changed_accessibility"] = true
				out["requires_target_app_restart"] = true
				note := "Enabled session D-Bus org.a11y.Status IsEnabled=true; restart already-open apps if their accessibility tree is still empty."
				if message != "" {
					message += " " + note
				} else {
					message = note
				}
				out["message"] = message
			}
		}
	}

	sessionType := derefOr(setup.After.Platform.XDGSessionType, "")
	desktopName := derefOr(setup.After.Platform.XDGCurrentDesktop, derefOr(setup.After.Platform.DesktopSession, ""))
	if isGnomeWayland(desktopName, sessionType) && !setup.After.Windowing.GnomeShellExtension.OK {
		wtRes, wtErr := t.caller.CallTool(ctx, "setup_window_targeting", map[string]any{})
		if wtErr == nil {
			var wt culWindowTargetingSetupReport
			if err := decodeToolJSON(wtRes, &wt); err == nil {
				out["window_targeting"] = map[string]any{
					"ok":                    wt.EnableCommand.OK || !wt.RequiresShellReload,
					"extension_dir":         wt.ExtensionDir,
					"wrote_files":           wt.WroteFiles,
					"requires_shell_reload": wt.RequiresShellReload,
					"message":               wt.Message,
				}
				out["requires_shell_reload"] = wt.RequiresShellReload
				if wt.Message != "" {
					if message != "" {
						message += " " + wt.Message
					} else {
						message = wt.Message
					}
					out["message"] = message
				}
			}
		}
	}

	return out, nil
}

func (t *Translator) handleApps(ctx context.Context) (map[string]any, error) {
	entries := desktop.Scan(t.desktopDirs)

	winRes, winErr := t.caller.CallTool(ctx, "list_windows", map[string]any{})
	var wins culListWindowsOutput
	if winErr == nil {
		_ = decodeToolJSON(winRes, &wins)
	}

	appRes, appErr := t.caller.CallTool(ctx, "list_apps", map[string]any{})
	var listed culListAppsOutput
	if appErr == nil {
		_ = decodeToolJSON(appRes, &listed)
	}

	if winErr != nil && appErr != nil {
		return nil, winErr
	}

	type aggApp struct {
		bundle       string
		name         string
		pid          int
		active       bool
		running      bool
		windowID     uint64
		windowsCount int
	}

	var order []string
	byKey := make(map[string]*aggApp)
	pidToKey := make(map[int]string)

	upsert := func(bundle, name string, pid int, active bool, winID uint64, countWindow bool) {
		bundle = strings.TrimSpace(bundle)
		name = strings.TrimSpace(name)

		// Enrich with XDG .desktop metadata if available.
		if bundle != "" {
			if e, ok := desktop.Resolve(entries, bundle); ok {
				if e.ID != "" {
					bundle = e.ID
				}
				if name == "" || strings.EqualFold(name, bundle) {
					name = e.Name
				}
			}
			bundle = normalizeBundleID(bundle)
		} else if name != "" {
			if e, ok := desktop.Resolve(entries, name); ok {
				bundle = normalizeBundleID(e.ID)
				if e.Name != "" {
					name = e.Name
				}
			}
		}

		if bundle == "" {
			bundle = name
		}
		if name == "" {
			name = bundle
		}
		if bundle == "" && pid == 0 {
			return
		}

		var key string
		if bundle != "" {
			key = "id:" + strings.ToLower(bundle)
		} else {
			key = fmt.Sprintf("pid:%d", pid)
		}
		if existingKey, ok := pidToKey[pid]; ok && pid > 0 {
			key = existingKey
		}

		agg, exists := byKey[key]
		if !exists {
			agg = &aggApp{
				bundle:  bundle,
				name:    name,
				pid:     pid,
				running: true,
			}
			byKey[key] = agg
			order = append(order, key)
		}
		if agg.bundle == "" && bundle != "" {
			agg.bundle = bundle
		}
		if agg.name == "" && name != "" {
			agg.name = name
		}
		if agg.pid == 0 && pid > 0 {
			agg.pid = pid
		}
		if active {
			agg.active = true
		}
		if countWindow {
			agg.windowsCount++
			if agg.windowID == 0 || active {
				agg.windowID = winID
			}
		}
		if pid > 0 {
			pidToKey[pid] = key
		}
	}

	for _, w := range wins.Windows {
		bundle := firstNonEmpty(derefStr(w.AppID), derefStr(w.WMClass))
		name := firstNonEmpty(derefStr(w.WMClass), derefStr(w.AppID), derefStr(w.Title))
		pid := derefInt(w.PID)
		upsert(bundle, name, pid, w.Focused, w.WindowID, true)
	}

	for _, a := range listed.AccessibleApps {
		name := derefStr(a.Name)
		pid := derefInt(a.PID)
		if name == "" && pid == 0 {
			continue
		}
		upsert("", name, pid, false, 0, false)
	}

	apps := make([]map[string]any, 0, len(order))
	for _, k := range order {
		a := byKey[k]
		row := map[string]any{
			"bundle":        a.bundle,
			"name":          a.name,
			"pid":           a.pid,
			"active":        a.active,
			"running":       a.running,
			"windows_count": a.windowsCount,
		}
		if a.windowID > 0 {
			row["window_id"] = a.windowID
		}
		apps = append(apps, row)
	}
	return map[string]any{"apps": apps}, nil
}

func (t *Translator) handleLaunchApp(ctx context.Context, args map[string]any) (map[string]any, error) {
	bundle := strArg(args, "bundle")
	if bundle == "" {
		return nil, errInvalidArg(`missing "bundle"`)
	}
	activates := boolArg(args, "activates", false)

	// Check if already running.
	if w, ok := t.findWindow(ctx, bundle, 0); ok {
		resolved := normalizeBundleID(firstNonEmpty(derefStr(w.AppID), bundle))
		return map[string]any{
			"launched":  true,
			"activates": activates,
			"app": map[string]any{
				"bundle": resolved,
				"name":   firstNonEmpty(derefStr(w.Title), resolved, bundle),
				"pid":    derefInt(w.PID),
			},
		}, nil
	}

	entry, pid, err := t.launchFn(ctx, t.desktopDirs, bundle)
	if err != nil {
		return nil, &CUError{Code: "app_not_found", Message: err.Error()}
	}

	// Poll briefly so the newly launched window registers before returning.
	resolvedBundle := normalizeBundleID(firstNonEmpty(entry.ID, bundle))
	resolvedName := firstNonEmpty(entry.Name, bundle)
	for i := 0; i < t.launchPolls; i++ {
		if w, ok := t.findWindow(ctx, resolvedBundle, pid); ok {
			if w.PID != nil && *w.PID > 0 {
				pid = *w.PID
			}
			if w.AppID != nil && *w.AppID != "" {
				resolvedBundle = normalizeBundleID(*w.AppID)
			}
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(t.launchWait):
		}
	}

	return map[string]any{
		"launched":  true,
		"activates": activates,
		"app": map[string]any{
			"bundle": resolvedBundle,
			"name":   resolvedName,
			"pid":    pid,
		},
	}, nil
}

func (t *Translator) handleWindows(ctx context.Context, args map[string]any) (map[string]any, error) {
	bundle := strArg(args, "bundle")
	pid, hasPID := intArg(args, "pid")

	res, err := t.caller.CallTool(ctx, "list_windows", map[string]any{})
	if err != nil {
		return nil, err
	}
	var listed culListWindowsOutput
	if err := decodeToolJSON(res, &listed); err != nil {
		return nil, fmt.Errorf("parse list_windows response: %w", err)
	}

	matched := make([]map[string]any, 0, len(listed.Windows))
	resolvedBundle := normalizeBundleID(bundle)
	resolvedPID := pid
	for _, w := range listed.Windows {
		if hasPID && pid > 0 && derefInt(w.PID) != pid {
			continue
		}
		if bundle != "" && !windowMatchesBundle(w, bundle) {
			continue
		}
		if resolvedBundle == "" {
			resolvedBundle = normalizeBundleID(firstNonEmpty(derefStr(w.AppID), derefStr(w.WMClass)))
		}
		if resolvedPID == 0 {
			resolvedPID = derefInt(w.PID)
		}
		var bounds any
		if w.Bounds != nil {
			bounds = map[string]any{
				"x": derefInt(w.Bounds.X),
				"y": derefInt(w.Bounds.Y),
				"w": w.Bounds.Width,
				"h": w.Bounds.Height,
			}
		}
		matched = append(matched, map[string]any{
			"id":        w.WindowID,
			"title":     derefStr(w.Title),
			"bounds":    bounds,
			"minimized": w.Hidden,
			"focused":   w.Focused,
		})
	}

	if (bundle != "" || (hasPID && pid > 0)) && len(matched) == 0 {
		q := bundle
		if q == "" {
			q = fmt.Sprintf("pid %d", pid)
		}
		return nil, errAppNotFound(q)
	}

	return map[string]any{
		"app": map[string]any{
			"bundle": resolvedBundle,
			"pid":    resolvedPID,
		},
		"windows": matched,
	}, nil
}

func (t *Translator) handleSnap(ctx context.Context, args map[string]any) (map[string]any, error) {
	snapArgs := make(map[string]any, len(args)+2)
	maps.Copy(snapArgs, args)
	snapArgs["include_screenshot"] = false
	return t.handleGetAppState(ctx, snapArgs)
}

func (t *Translator) handleGetAppState(ctx context.Context, args map[string]any) (map[string]any, error) {
	bundle := normalizeBundleID(strArg(args, "bundle"))
	pid, hasPID := intArg(args, "pid")
	winID, hasWinID := uint64Arg(args, "window_id")
	includeShot := boolArg(args, "include_screenshot", true)
	interactiveOnly := boolArg(args, "interactive_only", true)
	depth, hasDepth := intArg(args, "depth")
	maxWidth, hasMaxWidth := intArg(args, "screenshot_max_width")
	if !hasMaxWidth || maxWidth <= 0 {
		maxWidth = 1280
	}

	// depth == 0 with include_screenshot is Alma MCP's post-action screenshot-only
	// fast path. Capture via the screenshot tool so we skip AT-SPI traversal AND
	// preserve the previously cached ref table & snapshot_id.
	if hasDepth && depth == 0 && includeShot {
		shotArgs := map[string]any{
			"max_width": maxWidth,
		}
		if bundle != "" {
			shotArgs["bundle"] = bundle
		}
		if hasPID && pid > 0 {
			shotArgs["pid"] = pid
		}
		if hasWinID && winID > 0 {
			shotArgs["window_id"] = winID
		}
		if shotPath := strArg(args, "screenshot_path"); shotPath != "" {
			shotArgs["out"] = shotPath
		}
		shotObj, shotErr := t.handleShot(ctx, shotArgs, false)
		out := map[string]any{
			"app": map[string]any{
				"bundle": bundle,
				"name":   bundle,
				"pid":    pid,
			},
			"elements": []map[string]any{},
		}
		if shotErr != nil {
			out["screenshot_error"] = shotErr.Error()
		} else {
			out["screenshot"] = shotObj
		}
		return out, nil
	}

	// Launching is a separate, approval-gated MCP action. State reads never start programs.
	mcpArgs := map[string]any{
		"include_screenshot": includeShot,
		"interactive_only":   interactiveOnly,
	}
	if bundle != "" {
		mcpArgs["app_id"] = bundle
		mcpArgs["app_name_or_bundle_identifier"] = bundle
	}
	if hasPID && pid > 0 {
		mcpArgs["pid"] = pid
	}
	if hasWinID && winID > 0 {
		mcpArgs["window_id"] = winID
	}
	if hasDepth && depth > 0 {
		mcpArgs["max_depth"] = depth
	}
	if includeShot {
		mcpArgs["format"] = "jpeg"
		mcpArgs["max_width"] = maxWidth
	}

	res, err := t.caller.CallTool(ctx, "get_app_state", mcpArgs)
	if err != nil {
		return nil, err
	}
	var state culGetAppStateOutput
	if err := decodeToolJSON(res, &state); err != nil {
		return nil, fmt.Errorf("parse get_app_state response: %w", err)
	}

	snapID := derefStr(state.SnapshotID)
	resolvedPID := pid
	resolvedWinID := winID
	resolvedAppID := bundle
	windowTitle := ""
	var bounds *culWindowBounds
	var windowBounds map[string]any
	if state.WindowContext != nil {
		if state.WindowContext.PID != nil && *state.WindowContext.PID > 0 {
			resolvedPID = *state.WindowContext.PID
		}
		if state.WindowContext.WindowID > 0 {
			resolvedWinID = state.WindowContext.WindowID
		}
		if state.WindowContext.AppID != nil && *state.WindowContext.AppID != "" {
			resolvedAppID = normalizeBundleID(*state.WindowContext.AppID)
		}
		windowTitle = derefStr(state.WindowContext.Title)
		bounds = state.WindowContext.Bounds
		if bounds != nil {
			windowBounds = map[string]any{
				"x": derefInt(state.WindowContext.Bounds.X),
				"y": derefInt(state.WindowContext.Bounds.Y),
				"w": state.WindowContext.Bounds.Width,
				"h": state.WindowContext.Bounds.Height,
			}
		}
	}

	elements := t.storeRefs(snapID, resolvedPID, resolvedWinID, resolvedAppID, state.AccessibilityTree)

	axStatus := "populated"
	if len(elements) == 0 {
		axStatus = "empty_after_wakeup"
	}

	out := map[string]any{
		"snapshot_id": snapID,
		"ax_status":   axStatus,
		"app": map[string]any{
			"bundle": resolvedAppID,
			"name":   firstNonEmpty(windowTitle, resolvedAppID),
			"pid":    resolvedPID,
		},
		"window": map[string]any{
			"id":     resolvedWinID,
			"title":  windowTitle,
			"bounds": windowBounds,
		},
		"elements": elements,
	}

	if includeShot {
		shotPath := strArg(args, "screenshot_path")
		if shotPath == "" {
			shotPath = filepath.Join(t.tempDir, fmt.Sprintf("alma-cu-state-%d.jpg", time.Now().UnixNano()))
		}
		shotObj, shotErr := t.processScreenshot(res, state.Screenshot, shotPath, false, resolvedPID, resolvedWinID, resolvedAppID, bounds)
		if shotErr != nil {
			out["screenshot_error"] = shotErr.Error()
		} else if shotObj != nil {
			out["screenshot"] = shotObj
		} else if state.ScreenshotError != nil && *state.ScreenshotError != "" {
			out["screenshot_error"] = *state.ScreenshotError
		}
	}

	if state.Readiness.RecommendedNextStep != "" && len(state.Readiness.Blockers) > 0 {
		out["readiness_note"] = state.Readiness.RecommendedNextStep
	}
	return out, nil
}

func (t *Translator) handleClick(ctx context.Context, args map[string]any) (map[string]any, error) {
	button := strings.ToLower(strArg(args, "button"))
	if button == "" {
		button = "left"
	}
	clickCount, ok := intArg(args, "click_count")
	if !ok || clickCount <= 0 {
		clickCount = 1
	}
	strategy := strings.ToLower(strArg(args, "strategy"))
	if strategy == "" {
		strategy = "auto"
	}

	// Pixel click mode.
	if x, hasX := floatArg(args, "x"); hasX {
		y, hasY := floatArg(args, "y")
		if !hasY {
			return nil, errInvalidArg("click by pixel requires both x and y")
		}
		bundle := strArg(args, "bundle")
		pid, _ := intArg(args, "pid")
		winID, _ := uint64Arg(args, "window_id")
		coordSpace := strArg(args, "coord_space")
		if coordSpace == "" {
			coordSpace = "screenshot"
		}

		cx, cy, relative := t.translateCoords(x, y, coordSpace, pid, bundle)
		mcpArgs := map[string]any{
			"x":           cx,
			"y":           cy,
			"button":      button,
			"click_count": clickCount,
		}
		applyWindowTarget(mcpArgs, winID, pid, bundle)
		if relative && hasWindowTarget(mcpArgs) {
			mcpArgs["relative"] = true
		}

		out, fallback, note, err := t.callWithBackgroundFallback(ctx, "click", mcpArgs)
		if err != nil {
			return nil, err
		}
		reply := map[string]any{
			"clicked_at":  map[string]any{"x": cx, "y": cy},
			"button":      button,
			"clicks":      clickCount,
			"coord_space": coordSpace,
		}
		if fallback {
			reply["focused_fallback"] = true
			reply["delivery_note"] = note
		}
		if out != nil && out.Message != "" {
			reply["message"] = out.Message
		}
		return reply, nil
	}

	// Ref click mode.
	refStr := strArg(args, "ref")
	if refStr == "" {
		return nil, errInvalidArg(`click requires either "ref" or both "x" and "y"`)
	}
	entry, err := t.lookupRef(refStr, args)
	if err != nil {
		return nil, err
	}

	if strategy == "ax" {
		mcpArgs := map[string]any{
			"element_index": entry.ElementIndex,
		}
		if entry.SnapshotID != "" {
			mcpArgs["snapshot_id"] = entry.SnapshotID
		}
		if entry.ElementIdentifier != "" {
			mcpArgs["element_identifier"] = entry.ElementIdentifier
		}
		applyWindowTarget(mcpArgs, entry.WindowID, entry.PID, entry.AppID)
		res, err := t.caller.CallTool(ctx, "perform_action", mcpArgs)
		if err != nil {
			return nil, err
		}
		if _, err := parseActionResult(res, refStr); err != nil {
			return nil, err
		}
		return map[string]any{
			"clicked":  refStr,
			"strategy": "ax",
			"button":   button,
			"clicks":   clickCount,
		}, nil
	}

	mcpArgs := map[string]any{
		"element_index": entry.ElementIndex,
		"button":        button,
		"click_count":   clickCount,
	}
	if entry.SnapshotID != "" {
		mcpArgs["snapshot_id"] = entry.SnapshotID
	}
	applyWindowTarget(mcpArgs, entry.WindowID, entry.PID, entry.AppID)

	res, err := t.caller.CallTool(ctx, "click", mcpArgs)
	if err != nil {
		return nil, err
	}
	if _, err := parseActionResult(res, refStr); err != nil {
		return nil, err
	}
	return map[string]any{
		"clicked":  refStr,
		"strategy": strategy,
		"button":   button,
		"clicks":   clickCount,
	}, nil
}

func (t *Translator) handlePerformSecondaryAction(ctx context.Context, args map[string]any) (map[string]any, error) {
	if x, hasX := floatArg(args, "x"); hasX {
		y, hasY := floatArg(args, "y")
		if !hasY {
			return nil, errInvalidArg("perform_secondary_action by pixel requires both x and y")
		}
		bundle := strArg(args, "bundle")
		pid, _ := intArg(args, "pid")
		winID, _ := uint64Arg(args, "window_id")
		coordSpace := strArg(args, "coord_space")
		if coordSpace == "" {
			coordSpace = "screenshot"
		}
		cx, cy, relative := t.translateCoords(x, y, coordSpace, pid, bundle)
		mcpArgs := map[string]any{
			"x":      cx,
			"y":      cy,
			"button": "right",
		}
		applyWindowTarget(mcpArgs, winID, pid, bundle)
		if relative && hasWindowTarget(mcpArgs) {
			mcpArgs["relative"] = true
		}
		_, fallback, note, err := t.callWithBackgroundFallback(ctx, "click", mcpArgs)
		if err != nil {
			return nil, err
		}
		reply := map[string]any{"opened_menu_at": map[string]any{"x": cx, "y": cy}}
		if fallback {
			reply["focused_fallback"] = true
			reply["delivery_note"] = note
		}
		return reply, nil
	}

	refStr := strArg(args, "ref")
	if refStr == "" {
		return nil, errInvalidArg(`perform_secondary_action requires "ref" or "x"/"y"`)
	}
	entry, err := t.lookupRef(refStr, args)
	if err != nil {
		return nil, err
	}

	if action := strArg(args, "action"); action != "" {
		mcpArgs := map[string]any{
			"element_index": entry.ElementIndex,
			"action":        action,
		}
		if entry.SnapshotID != "" {
			mcpArgs["snapshot_id"] = entry.SnapshotID
		}
		if entry.ElementIdentifier != "" {
			mcpArgs["element_identifier"] = entry.ElementIdentifier
		}
		applyWindowTarget(mcpArgs, entry.WindowID, entry.PID, entry.AppID)
		res, err := t.caller.CallTool(ctx, "perform_action", mcpArgs)
		if err != nil {
			return nil, err
		}
		if _, err := parseActionResult(res, refStr); err != nil {
			return nil, err
		}
		return map[string]any{"performed": action, "ref": refStr}, nil
	}

	mcpArgs := map[string]any{
		"element_index": entry.ElementIndex,
		"button":        "right",
	}
	if entry.SnapshotID != "" {
		mcpArgs["snapshot_id"] = entry.SnapshotID
	}
	applyWindowTarget(mcpArgs, entry.WindowID, entry.PID, entry.AppID)
	res, err := t.caller.CallTool(ctx, "click", mcpArgs)
	if err != nil {
		return nil, err
	}
	if _, err := parseActionResult(res, refStr); err != nil {
		return nil, err
	}
	return map[string]any{"opened_menu": refStr}, nil
}

func (t *Translator) handleDrag(ctx context.Context, args map[string]any) (map[string]any, error) {
	sx, hasSX := floatArg(args, "start_x")
	sy, hasSY := floatArg(args, "start_y")
	ex, hasEX := floatArg(args, "end_x")
	ey, hasEY := floatArg(args, "end_y")
	if !hasSX || !hasSY || !hasEX || !hasEY {
		return nil, errInvalidArg("drag requires start_x, start_y, end_x, and end_y")
	}

	bundle := strArg(args, "bundle")
	pid, _ := intArg(args, "pid")
	winID, _ := uint64Arg(args, "window_id")
	coordSpace := strArg(args, "coord_space")
	if coordSpace == "" {
		coordSpace = "screenshot"
	}

	// The backend only accepts absolute capture pixels for drag. Resolve both
	// points from the same frame, and reject ambiguous scaled monitor geometry.
	scale, ox, oy := 1.0, 0, 0
	if !strings.EqualFold(coordSpace, "screen") {
		m, ok := t.lookupShotMapping(pid, normalizeBundleID(bundle))
		if !ok || m.Scale <= 0 || (pid > 0 && m.PID != pid) ||
			(bundle != "" && normalizeBundleID(m.AppID) != normalizeBundleID(bundle)) ||
			(winID > 0 && m.WindowID != winID) {
			return nil, errInvalidArg("drag requires a matching screenshot or coord_space=screen")
		}
		scale = m.Scale
		if m.CroppedToWindow {
			b := m.CropBounds
			if b == nil || b.X == nil || b.Y == nil || b.Width+min(0, *b.X) != m.CoordWidth || b.Height+min(0, *b.Y) != m.CoordHeight {
				return nil, errInvalidArg("cannot verify screenshot crop origin; use coord_space=screen")
			}
			ox, oy = max(0, *b.X), max(0, *b.Y)
		}
	}
	csx, csy := ox+int(math.Round(sx/scale)), oy+int(math.Round(sy/scale))
	cex, cey := ox+int(math.Round(ex/scale)), oy+int(math.Round(ey/scale))

	mcpArgs := map[string]any{
		"start_x": csx,
		"start_y": csy,
		"end_x":   cex,
		"end_y":   cey,
	}
	applyWindowTarget(mcpArgs, winID, pid, bundle)

	var fallback bool
	var note string
	var err error
	if hasWindowTarget(mcpArgs) {
		_, fallback, note, err = t.callWithBackgroundFallback(ctx, "drag", mcpArgs)
	} else {
		var res *mcp.CallToolResult
		res, err = t.caller.CallTool(ctx, "drag", mcpArgs)
		if err == nil {
			_, err = parseActionResult(res, "")
		}
	}
	if err != nil {
		return nil, err
	}

	reply := map[string]any{
		"dragged": map[string]any{
			"from":        map[string]any{"x": csx, "y": csy},
			"to":          map[string]any{"x": cex, "y": cey},
			"coord_space": coordSpace,
		},
	}
	if fallback {
		reply["focused_fallback"] = true
		reply["delivery_note"] = note
	}
	return reply, nil
}

func (t *Translator) handleType(ctx context.Context, args map[string]any) (map[string]any, error) {
	refStr := strArg(args, "ref")
	if refStr == "" {
		return nil, errInvalidArg(`missing "ref"`)
	}
	text, ok := rawStrArg(args, "text")
	if !ok {
		return nil, errInvalidArg(`missing "text"`)
	}
	replace := boolArg(args, "replace", true)

	entry, err := t.lookupRef(refStr, args)
	if err != nil {
		return nil, err
	}

	if replace {
		mcpArgs := map[string]any{
			"element_index": entry.ElementIndex,
			"value":         text,
		}
		if entry.SnapshotID != "" {
			mcpArgs["snapshot_id"] = entry.SnapshotID
		}
		if entry.ElementIdentifier != "" {
			mcpArgs["element_identifier"] = entry.ElementIdentifier
		}
		applyWindowTarget(mcpArgs, entry.WindowID, entry.PID, entry.AppID)
		res, err := t.caller.CallTool(ctx, "set_value", mcpArgs)
		if err != nil {
			return nil, err
		}
		if _, err := parseActionResult(res, refStr); err != nil {
			return nil, err
		}
		return map[string]any{
			"typed":  refStr,
			"length": utf8.RuneCountInString(text),
		}, nil
	}

	mcpArgs := map[string]any{
		"text":          text,
		"element_index": entry.ElementIndex,
	}
	if entry.SnapshotID != "" {
		mcpArgs["snapshot_id"] = entry.SnapshotID
	}
	if entry.ElementIdentifier != "" {
		mcpArgs["element_identifier"] = entry.ElementIdentifier
	}
	if hasNonASCII(text) {
		mcpArgs["paste_fallback"] = true
	}
	applyWindowTarget(mcpArgs, entry.WindowID, entry.PID, entry.AppID)
	_, fallback, note, err := t.callWithBackgroundFallback(ctx, "type_text", mcpArgs)
	if err != nil {
		return nil, err
	}
	reply := map[string]any{
		"typed":  refStr,
		"length": utf8.RuneCountInString(text),
	}
	if fallback {
		reply["focused_fallback"] = true
		reply["delivery_note"] = note
	}
	return reply, nil
}

func (t *Translator) handleTypeText(ctx context.Context, args map[string]any) (map[string]any, error) {
	text, ok := rawStrArg(args, "text")
	if !ok {
		return nil, errInvalidArg(`missing "text"`)
	}
	refStr := strArg(args, "ref")
	bundle := strArg(args, "bundle")
	pid, _ := intArg(args, "pid")
	winID, _ := uint64Arg(args, "window_id")

	mcpArgs := map[string]any{
		"text": text,
	}
	if hasNonASCII(text) {
		mcpArgs["paste_fallback"] = true
	}

	method := "keyboard"
	if refStr != "" {
		entry, err := t.lookupRef(refStr, args)
		if err != nil {
			return nil, err
		}
		mcpArgs["element_index"] = entry.ElementIndex
		if entry.SnapshotID != "" {
			mcpArgs["snapshot_id"] = entry.SnapshotID
		}
		if entry.ElementIdentifier != "" {
			mcpArgs["element_identifier"] = entry.ElementIdentifier
		}
		if pid == 0 {
			pid = entry.PID
		}
		if winID == 0 {
			winID = entry.WindowID
		}
		if bundle == "" {
			bundle = entry.AppID
		}
		method = "atspi_element"
	}
	applyWindowTarget(mcpArgs, winID, pid, bundle)

	out, fallback, note, err := t.callWithBackgroundFallback(ctx, "type_text", mcpArgs)
	if err != nil {
		return nil, err
	}
	if fallback {
		method = "focused_keyboard"
	} else if out != nil && out.Background != nil && out.Background.Route != nil && *out.Background.Route != "" {
		method = *out.Background.Route
	}

	reply := map[string]any{
		"typed":  true,
		"length": utf8.RuneCountInString(text),
		"method": method,
	}
	if fallback {
		reply["focused_fallback"] = true
		reply["delivery_note"] = note
	}
	return reply, nil
}

func (t *Translator) handlePress(ctx context.Context, args map[string]any) (map[string]any, error) {
	refStr := strArg(args, "ref")
	key := strArg(args, "key")
	if refStr == "" || key == "" {
		return nil, errInvalidArg(`press requires both "ref" and "key"`)
	}
	entry, err := t.lookupRef(refStr, args)
	if err != nil {
		return nil, err
	}

	lower := strings.ToLower(strings.TrimSpace(key))
	if lower == "showmenu" || lower == "show_menu" || lower == "menu" {
		return t.handlePerformSecondaryAction(ctx, map[string]any{"ref": refStr})
	}

	normalized := NormalizeKeyChord(key)
	mcpArgs := map[string]any{
		"key":           normalized,
		"element_index": entry.ElementIndex,
	}
	if entry.SnapshotID != "" {
		mcpArgs["snapshot_id"] = entry.SnapshotID
	}
	if entry.ElementIdentifier != "" {
		mcpArgs["element_identifier"] = entry.ElementIdentifier
	}
	applyWindowTarget(mcpArgs, entry.WindowID, entry.PID, entry.AppID)

	_, fallback, note, err := t.callWithBackgroundFallback(ctx, "press_key", mcpArgs)
	if err != nil {
		return nil, err
	}
	reply := map[string]any{"pressed": normalized}
	if fallback {
		reply["focused_fallback"] = true
		reply["delivery_note"] = note
	}
	return reply, nil
}

func (t *Translator) handlePressKey(ctx context.Context, args map[string]any) (map[string]any, error) {
	key := strArg(args, "key")
	if key == "" {
		return nil, errInvalidArg(`missing "key"`)
	}
	normalized := NormalizeKeyChord(key)
	bundle := strArg(args, "bundle")
	pid, _ := intArg(args, "pid")
	winID, _ := uint64Arg(args, "window_id")

	mcpArgs := map[string]any{
		"key": normalized,
	}
	applyWindowTarget(mcpArgs, winID, pid, bundle)

	out, fallback, note, err := t.callWithBackgroundFallback(ctx, "press_key", mcpArgs)
	if err != nil {
		return nil, err
	}

	via := "keyboard"
	if fallback {
		via = "focused_keyboard"
	} else if out != nil && out.Background != nil && out.Background.Route != nil && *out.Background.Route != "" {
		via = *out.Background.Route
	}

	reply := map[string]any{
		"pressed":   normalized,
		"delivered": true,
		"via":       via,
	}
	if fallback {
		reply["focused_fallback"] = true
		reply["delivery_note"] = note
	}
	return reply, nil
}

func (t *Translator) handleSetValue(ctx context.Context, args map[string]any) (map[string]any, error) {
	refStr := strArg(args, "ref")
	if refStr == "" {
		return nil, errInvalidArg(`missing "ref"`)
	}
	rawVal, exists := args["value"]
	if !exists || rawVal == nil {
		return nil, errInvalidArg(`missing "value"`)
	}
	entry, err := t.lookupRef(refStr, args)
	if err != nil {
		return nil, err
	}

	valStr := stringifyValue(rawVal)
	mcpArgs := map[string]any{
		"element_index": entry.ElementIndex,
		"value":         valStr,
	}
	if entry.SnapshotID != "" {
		mcpArgs["snapshot_id"] = entry.SnapshotID
	}
	if entry.ElementIdentifier != "" {
		mcpArgs["element_identifier"] = entry.ElementIdentifier
	}
	applyWindowTarget(mcpArgs, entry.WindowID, entry.PID, entry.AppID)

	res, err := t.caller.CallTool(ctx, "set_value", mcpArgs)
	if err != nil {
		return nil, err
	}
	out, err := parseActionResult(res, refStr)
	if err != nil {
		return nil, err
	}
	reply := map[string]any{"set": refStr}
	if out.Verified != nil {
		reply["verified"] = *out.Verified
	}
	return reply, nil
}

func (t *Translator) handleScroll(ctx context.Context, args map[string]any) (map[string]any, error) {
	dir := strings.ToLower(strArg(args, "direction"))
	if dir == "" {
		return nil, errInvalidArg(`missing "direction"`)
	}
	pages, hasPages := floatArg(args, "pages")
	if !hasPages || pages == 0 {
		pages = 1
	}

	mcpArgs := map[string]any{
		"direction": dir,
		"pages":     pages,
	}

	refStr := strArg(args, "ref")
	bundle := strArg(args, "bundle")
	pid, _ := intArg(args, "pid")
	winID, _ := uint64Arg(args, "window_id")

	if refStr != "" {
		entry, err := t.lookupRef(refStr, args)
		if err != nil {
			return nil, err
		}
		mcpArgs["element_index"] = entry.ElementIndex
		if entry.SnapshotID != "" {
			mcpArgs["snapshot_id"] = entry.SnapshotID
		}
		if pid == 0 {
			pid = entry.PID
		}
		if winID == 0 {
			winID = entry.WindowID
		}
		if bundle == "" {
			bundle = entry.AppID
		}
	} else if x, hasX := floatArg(args, "x"); hasX {
		if y, hasY := floatArg(args, "y"); hasY {
			coordSpace := strArg(args, "coord_space")
			if coordSpace == "" {
				coordSpace = "screenshot"
			}
			cx, cy, relative := t.translateCoords(x, y, coordSpace, pid, bundle)
			mcpArgs["x"] = cx
			mcpArgs["y"] = cy
			if relative && (winID > 0 || pid > 0 || bundle != "") {
				mcpArgs["relative"] = true
			}
		}
	}
	applyWindowTarget(mcpArgs, winID, pid, bundle)

	_, fallback, note, err := t.callWithBackgroundFallback(ctx, "scroll", mcpArgs)
	if err != nil {
		return nil, err
	}
	reply := map[string]any{
		"scrolled": dir,
		"pages":    pages,
	}
	if fallback {
		reply["focused_fallback"] = true
		reply["delivery_note"] = note
	}
	return reply, nil
}

func (t *Translator) handleRaise(ctx context.Context, args map[string]any) (map[string]any, error) {
	bundle := strArg(args, "bundle")
	pid, _ := intArg(args, "pid")
	winID, _ := uint64Arg(args, "window_id")
	if bundle == "" && pid <= 0 && winID == 0 {
		return nil, errInvalidArg(`raise requires "bundle", "pid", or "window_id"`)
	}

	mcpArgs := map[string]any{}
	applyWindowTarget(mcpArgs, winID, pid, bundle)
	res, err := t.caller.CallTool(ctx, "activate_window", mcpArgs)
	if err != nil {
		return nil, err
	}
	var out culActivateWindowOutput
	if err := decodeToolJSON(res, &out); err != nil {
		if res.IsError {
			return nil, &CUError{Code: "internal", Message: mcpbridge.TextSummary(res)}
		}
		return nil, err
	}
	if !out.OK {
		msg := firstNonEmpty(derefStr(out.Error), derefStr(out.Message), "activate_window failed")
		return nil, &CUError{Code: "app_not_found", Message: msg}
	}
	return map[string]any{"raised": true}, nil
}

func (t *Translator) handleShot(ctx context.Context, args map[string]any, fullScreen bool) (map[string]any, error) {
	outPath := strArg(args, "out")
	inline := boolArg(args, "inline", false)
	if outPath == "" && !inline {
		outPath = filepath.Join(t.tempDir, fmt.Sprintf("alma-cu-shot-%d.jpg", time.Now().UnixNano()))
	}

	mcpArgs := map[string]any{
		"format": "jpeg",
	}
	if fullScreen {
		mcpArgs["full_screen"] = true
	} else {
		bundle := strArg(args, "bundle")
		pid, _ := intArg(args, "pid")
		winID, _ := uint64Arg(args, "window_id")
		applyWindowTarget(mcpArgs, winID, pid, bundle)
	}
	if maxW, ok := intArg(args, "max_width"); ok && maxW > 0 {
		mcpArgs["max_width"] = maxW
	}
	if q, ok := floatArg(args, "quality"); ok && q > 0 {
		qInt := int(math.Round(q))
		if q <= 1.0 {
			qInt = int(math.Round(q * 100.0))
		}
		if qInt < 1 {
			qInt = 1
		}
		if qInt > 95 {
			qInt = 95
		}
		mcpArgs["quality"] = qInt
	}

	res, err := t.caller.CallTool(ctx, "screenshot", mcpArgs)
	if err != nil {
		return nil, err
	}
	if res.IsError {
		return nil, &CUError{Code: "sc_not_granted", Message: mcpbridge.TextSummary(res)}
	}

	var summary culScreenshotSummary
	_ = decodeToolJSON(res, &summary)

	pid, _ := intArg(args, "pid")
	winID, _ := uint64Arg(args, "window_id")
	bundle := strArg(args, "bundle")

	var bounds *culWindowBounds
	if summary.CroppedToWindow != nil && *summary.CroppedToWindow {
		if w, ok := t.findWindow(ctx, bundle, pid); ok && (winID == 0 || winID == w.WindowID) {
			bounds = w.Bounds
			winID = w.WindowID
		}
	}
	shotObj, err := t.processScreenshot(res, &summary, outPath, inline, pid, winID, bundle, bounds)
	if err != nil {
		return nil, err
	}
	return shotObj, nil
}

func (t *Translator) handleLens(ctx context.Context, args map[string]any) (map[string]any, error) {
	if enabled, ok := rawBoolArg(args, "enabled"); ok {
		t.mu.Lock()
		t.lensEnabled = enabled
		t.mu.Unlock()

		val := "0"
		if enabled {
			val = "1"
		}
		if err := t.caller.SetEnvAndRestart(ctx, "COMPUTER_USE_LINUX_INDICATOR", val); err != nil {
			return nil, err
		}
	}

	t.mu.Lock()
	enabled := t.lensEnabled
	t.mu.Unlock()
	return map[string]any{
		"enabled": enabled,
		"fog":     false,
	}, nil
}

// --- Background-first + foreground fallback ---

func (t *Translator) callWithBackgroundFallback(
	ctx context.Context,
	tool string,
	baseArgs map[string]any,
) (*culActionToolOutput, bool, string, error) {
	bgArgs := cloneMap(baseArgs)
	bgArgs["delivery"] = "background"

	res, err := t.caller.CallTool(ctx, tool, bgArgs)
	if err != nil {
		return nil, false, "", err
	}
	out, parseErr := parseActionResultAllowRetry(res)
	if parseErr != nil {
		return nil, false, "", parseErr
	}

	// Case 1: computer-use-linux returned the one-time notice asking to retry for focused delivery.
	if out.Background != nil && out.Background.RetryToContinue != nil && *out.Background.RetryToContinue {
		reason := derefStr(out.Background.Reason)
		focusArgs := cloneMap(baseArgs)
		focusArgs["delivery"] = "focus"
		// Element/browser_tab selectors cannot be paired with delivery="focus" in
		// computer-use-linux (BackgroundKeyboardParams::background refuses them).
		if tool == "type_text" || tool == "press_key" {
			delete(focusArgs, "element_index")
			delete(focusArgs, "element_identifier")
			delete(focusArgs, "snapshot_id")
		}
		retryRes, retryErr := t.caller.CallTool(ctx, tool, focusArgs)
		if retryErr != nil {
			return nil, true, "", retryErr
		}
		retryOut, retryParseErr := parseActionResult(retryRes, "")
		if retryParseErr != nil {
			return nil, true, "", retryParseErr
		}
		note := buildFallbackNote(reason)
		return retryOut, true, note, nil
	}

	if !out.OK {
		return nil, false, "", classifyActionError(out.Message, "")
	}

	// Case 2: computer-use-linux already fell back to focus on a subsequent call in the same session.
	if out.Background != nil && out.Background.Requested && !out.Background.Used {
		note := buildFallbackNote(derefStr(out.Background.Reason))
		return out, true, note, nil
	}

	return out, false, "", nil
}

func buildFallbackNote(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason != "" {
		return fmt.Sprintf("Background delivery unavailable (%s); retried with focused window delivery, so focus moved to the target app.", reason)
	}
	return "Background delivery is unavailable for this desktop/window; delivered with normal focused window input, so focus moved to the target app."
}

// --- Screenshot handling & coordinate scaling ---

func (t *Translator) processScreenshot(
	res *mcp.CallToolResult,
	summary *culScreenshotSummary,
	outPath string,
	inline bool,
	pid int,
	winID uint64,
	appID string,
	bounds *culWindowBounds,
) (map[string]any, error) {
	imgB64, mimeType, hasImg := mcpbridge.FirstImage(res)
	var imgBytes []byte
	if hasImg {
		decoded, err := base64.StdEncoding.DecodeString(imgB64)
		if err != nil {
			return nil, fmt.Errorf("decode screenshot base64: %w", err)
		}
		imgBytes = decoded
	} else if summary != nil && summary.FilePath != nil && *summary.FilePath != "" {
		b, err := os.ReadFile(*summary.FilePath)
		if err != nil {
			return nil, fmt.Errorf("read screenshot file %s: %w", *summary.FilePath, err)
		}
		imgBytes = b
		mimeType = summary.MimeType
	} else {
		return nil, nil
	}

	jpegBytes, width, height, err := ensureJPEG(imgBytes, mimeType)
	if err != nil {
		return nil, err
	}
	if summary != nil {
		if width == 0 && summary.Width > 0 {
			width = summary.Width
		}
		if height == 0 && summary.Height > 0 {
			height = summary.Height
		}
	}

	if outPath != "" {
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			return nil, fmt.Errorf("create screenshot dir: %w", err)
		}
		if err := os.WriteFile(outPath, jpegBytes, 0o600); err != nil {
			return nil, fmt.Errorf("write screenshot %s: %w", outPath, err)
		}
	}

	scale := 1.0
	coordW := width
	coordH := height
	// get_app_state omits cropped_to_window for targeted captures.
	cropped := bounds != nil || winID > 0 || pid > 0 || appID != ""
	if summary != nil {
		if summary.Scale > 0 {
			scale = summary.Scale
		}
		if summary.CoordinateWidth > 0 {
			coordW = summary.CoordinateWidth
		}
		if summary.CoordinateHeight > 0 {
			coordH = summary.CoordinateHeight
		}
		if summary.CroppedToWindow != nil {
			cropped = *summary.CroppedToWindow
		}
	}

	mapping := ShotMapping{
		Scale:           scale,
		WindowID:        winID,
		PID:             pid,
		AppID:           appID,
		CroppedToWindow: cropped,
		CropBounds:      bounds,
		Width:           width,
		Height:          height,
		CoordWidth:      coordW,
		CoordHeight:     coordH,
	}
	t.storeShotMapping(mapping)

	b64 := base64.StdEncoding.EncodeToString(jpegBytes)
	shotObj := map[string]any{
		"path":     outPath,
		"width":    width,
		"height":   height,
		"data_url": "data:image/jpeg;base64," + b64,
	}
	if inline {
		shotObj["data"] = b64
	}
	return shotObj, nil
}

func ensureJPEG(raw []byte, mimeType string) ([]byte, int, int, error) {
	isJPEG := strings.EqualFold(mimeType, "image/jpeg") ||
		strings.EqualFold(mimeType, "image/jpg") ||
		(len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xD8)

	if isJPEG {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
		if err == nil {
			return raw, cfg.Width, cfg.Height, nil
		}
		return raw, 0, 0, nil
	}

	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("decode screenshot image (%s): %w", mimeType, err)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		return nil, 0, 0, fmt.Errorf("encode screenshot jpeg: %w", err)
	}
	b := img.Bounds()
	return buf.Bytes(), b.Dx(), b.Dy(), nil
}

func (t *Translator) storeShotMapping(m ShotMapping) {
	t.mu.Lock()
	defer t.mu.Unlock()
	cp := m
	t.lastShot = &cp
	if m.PID > 0 {
		t.lastShotByPID[m.PID] = m
	}
	if m.AppID != "" {
		t.lastShotByApp[strings.ToLower(m.AppID)] = m
	}
}

func (t *Translator) lookupShotMapping(pid int, appID string) (ShotMapping, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if pid > 0 {
		if m, ok := t.lastShotByPID[pid]; ok {
			return m, true
		}
	}
	if appID != "" {
		if m, ok := t.lastShotByApp[strings.ToLower(appID)]; ok {
			return m, true
		}
	}
	if pid == 0 && appID == "" && t.lastShot != nil {
		return *t.lastShot, true
	}
	return ShotMapping{}, false
}

func (t *Translator) translateCoords(x, y float64, coordSpace string, pid int, appID string) (int, int, bool) {
	if strings.EqualFold(coordSpace, "screen") {
		return int(math.Round(x)), int(math.Round(y)), false
	}
	m, ok := t.lookupShotMapping(pid, appID)
	if !ok || m.Scale <= 0 {
		return int(math.Round(x)), int(math.Round(y)), false
	}
	return int(math.Round(x / m.Scale)), int(math.Round(y / m.Scale)), m.CroppedToWindow
}

// --- Ref store ---

func (t *Translator) storeRefs(snapID string, pid int, winID uint64, appID string, nodes []culNode) []map[string]any {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.refs = make(map[string]RefEntry, len(nodes))
	// Scope refs to this read, including across daemon restarts and shared clients.
	prefix := rand.Text()

	elements := make([]map[string]any, 0, len(nodes))
	for i, n := range nodes {
		ref := fmt.Sprintf("e%d-%s", i+1, prefix)
		name := derefStr(n.Name)
		var bounds *Bounds
		if n.Bounds != nil {
			bounds = &Bounds{
				X: n.Bounds.X,
				Y: n.Bounds.Y,
				W: n.Bounds.Width,
				H: n.Bounds.Height,
			}
		}
		entry := RefEntry{
			Ref:               ref,
			SnapshotID:        snapID,
			ElementIndex:      n.Index,
			ElementIdentifier: n.ObjectRef,
			PID:               pid,
			WindowID:          winID,
			AppID:             appID,
			Role:              n.Role,
			Name:              name,
			Actions:           append([]string(nil), n.Actions...),
			Bounds:            bounds,
		}
		t.refs[ref] = entry

		el := map[string]any{
			"ref":           ref,
			"element_index": n.Index,
			"role":          n.Role,
		}
		// AT-SPI uses sensitive for controls that can be operated. Some
		// compact nodes omit states entirely, so do not label those disabled.
		enabled := len(n.States) == 0
		for _, state := range n.States {
			if state == "sensitive" || state == "enabled" {
				enabled = true
			}
			if state == "focused" {
				el["focused"] = true
			}
		}
		el["enabled"] = enabled
		if name != "" {
			el["name"] = name
			el["title"] = name
		}
		if desc := derefStr(n.Description); desc != "" {
			el["description"] = desc
		}
		if n.Text != nil && n.Text.Content != nil && *n.Text.Content != "" {
			el["value"] = *n.Text.Content
		} else if n.Value != nil {
			if n.Value.Text != nil && *n.Value.Text != "" {
				el["value"] = *n.Value.Text
			} else {
				el["value"] = n.Value.Current
			}
		}
		if bounds != nil {
			el["bounds"] = bounds
		}
		if len(n.Actions) > 0 {
			el["actions"] = []string(n.Actions)
		}
		if len(n.States) > 0 {
			el["states"] = n.States
		}
		if n.SupportsEditableText {
			el["editable"] = true
		}
		elements = append(elements, el)
	}
	return elements
}

func (t *Translator) lookupRef(ref string, args map[string]any) (RefEntry, error) {
	t.mu.Lock()
	entry, ok := t.refs[strings.TrimSpace(ref)]
	t.mu.Unlock()
	if !ok {
		return RefEntry{}, errRefStale(ref, "")
	}
	bundle := normalizeBundleID(strArg(args, "bundle"))
	pid, _ := intArg(args, "pid")
	window, _ := uint64Arg(args, "window_id")
	if (bundle != "" && bundle != entry.AppID) || (pid > 0 && pid != entry.PID) || (window > 0 && window != entry.WindowID) {
		return RefEntry{}, errInvalidArg("target conflicts with the element reference")
	}
	return entry, nil
}

// --- Key chord normalizer ---

var keyTokenMap = map[string]string{
	// Modifiers
	"cmd":       "Super",
	"command":   "Super",
	"super":     "Super",
	"super_l":   "Super",
	"super_r":   "Super",
	"meta":      "Super",
	"meta_l":    "Super",
	"meta_r":    "Super",
	"ctrl":      "Ctrl",
	"control":   "Ctrl",
	"control_l": "Ctrl",
	"control_r": "Ctrl",
	"opt":       "Alt",
	"option":    "Alt",
	"alt":       "Alt",
	"alt_l":     "Alt",
	"alt_r":     "Alt",
	"shift":     "Shift",
	"shift_l":   "Shift",
	"shift_r":   "Shift",
	// Named keys
	"return":         "Return",
	"enter":          "Return",
	"kp_enter":       "kp_enter",
	"kpenter":        "kp_enter",
	"esc":            "Escape",
	"escape":         "Escape",
	"tab":            "Tab",
	"space":          "Space",
	"backspace":      "BackSpace",
	"delete":         "BackSpace",
	"del":            "Delete",
	"forwarddelete":  "Delete",
	"forward_delete": "Delete",
	"home":           "Home",
	"end":            "End",
	"pageup":         "Page_Up",
	"page_up":        "Page_Up",
	"prior":          "Page_Up",
	"pagedown":       "Page_Down",
	"page_down":      "Page_Down",
	"next":           "Page_Down",
	"up":             "Up",
	"arrowup":        "Up",
	"down":           "Down",
	"arrowdown":      "Down",
	"left":           "Left",
	"arrowleft":      "Left",
	"right":          "Right",
	"arrowright":     "Right",
	"f1":             "F1",
	"f2":             "F2",
	"f3":             "F3",
	"f4":             "F4",
	"f5":             "F5",
	"f6":             "F6",
	"f7":             "F7",
	"f8":             "F8",
	"f9":             "F9",
	"f10":            "F10",
	"f11":            "F11",
	"f12":            "F12",
}

// NormalizeKeyChord translates Alma/macOS/Sky key chords (e.g. "cmd+s",
// "opt+esc", "Control_L+Shift+t", "pageup") into computer-use-linux press_key syntax.
func NormalizeKeyChord(chord string) string {
	parts := strings.Split(chord, "+")
	out := make([]string, 0, len(parts))
	for _, raw := range parts {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			continue
		}
		lower := strings.ToLower(tok)
		if mapped, ok := keyTokenMap[lower]; ok {
			out = append(out, mapped)
		} else {
			out = append(out, lower)
		}
	}
	return strings.Join(out, "+")
}

// --- Helpers ---

func (t *Translator) findWindow(ctx context.Context, bundle string, pid int) (culWindowInfo, bool) {
	res, err := t.caller.CallTool(ctx, "list_windows", map[string]any{})
	if err != nil {
		return culWindowInfo{}, false
	}
	var listed culListWindowsOutput
	if err := decodeToolJSON(res, &listed); err != nil {
		return culWindowInfo{}, false
	}
	for _, w := range listed.Windows {
		if pid > 0 && derefInt(w.PID) == pid {
			return w, true
		}
		if bundle != "" && windowMatchesBundle(w, bundle) {
			return w, true
		}
	}
	return culWindowInfo{}, false
}

func windowMatchesBundle(w culWindowInfo, bundle string) bool {
	q := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(bundle), ".desktop"))
	if q == "" {
		return false
	}
	candidates := []string{derefStr(w.AppID), derefStr(w.WMClass)}
	for _, c := range candidates {
		cl := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(c), ".desktop"))
		if cl == "" {
			continue
		}
		if cl == q {
			return true
		}
		if !strings.Contains(q, ".") {
			if idx := strings.LastIndex(cl, "."); idx >= 0 && cl[idx+1:] == q {
				return true
			}
		}
	}
	title := strings.ToLower(derefStr(w.Title))
	return title != "" && strings.Contains(title, q)
}

func applyWindowTarget(dst map[string]any, winID uint64, pid int, bundle string) {
	if winID > 0 {
		dst["window_id"] = winID
	}
	if pid > 0 {
		dst["pid"] = pid
	}
	if bundle != "" {
		dst["app_id"] = bundle
	}
}

func hasWindowTarget(args map[string]any) bool {
	_, hasW := args["window_id"]
	_, hasP := args["pid"]
	_, hasA := args["app_id"]
	return hasW || hasP || hasA
}

func decodeToolJSON(res *mcp.CallToolResult, dst any) error {
	payload, err := mcpbridge.JSONPayload(res)
	if err != nil {
		return err
	}
	return json.Unmarshal(payload, dst)
}

func parseActionResult(res *mcp.CallToolResult, ref string) (*culActionToolOutput, error) {
	out, err := parseActionResultAllowRetry(res)
	if err != nil {
		return nil, err
	}
	if !out.OK {
		return nil, classifyActionError(out.Message, ref)
	}
	return out, nil
}

func parseActionResultAllowRetry(res *mcp.CallToolResult) (*culActionToolOutput, error) {
	var out culActionToolOutput
	if err := decodeToolJSON(res, &out); err != nil {
		if res != nil && res.IsError {
			return nil, classifyActionError(mcpbridge.TextSummary(res), "")
		}
		return nil, fmt.Errorf("parse action result: %w", err)
	}
	return &out, nil
}

func classifyActionError(msg, ref string) error {
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "snapshot_id") || strings.Contains(lower, "no longer valid") || strings.Contains(lower, "cached snapshot") {
		return errRefStale(ref, msg)
	}
	if strings.Contains(lower, "no window") || strings.Contains(lower, "not found") && strings.Contains(lower, "window") {
		return &CUError{Code: "app_not_found", Message: msg}
	}
	if msg == "" {
		msg = "computer-use-linux action failed"
	}
	return &CUError{Code: "internal", Message: msg}
}

func isGnomeWayland(desktopName, sessionType string) bool {
	return strings.Contains(strings.ToLower(desktopName), "gnome") &&
		strings.EqualFold(strings.TrimSpace(sessionType), "wayland")
}

func hasNonASCII(s string) bool {
	for _, r := range s {
		if r > 127 {
			return true
		}
	}
	return false
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func derefOr(p *string, fallback string) string {
	if p == nil || strings.TrimSpace(*p) == "" {
		return fallback
	}
	return *p
}

func derefInt(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func normalizeBundleID(id string) string {
	id = strings.TrimSpace(id)
	const suffix = ".desktop"
	if len(id) > len(suffix) && strings.EqualFold(id[len(id)-len(suffix):], suffix) {
		return id[:len(id)-len(suffix)]
	}
	return id
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func cloneMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	maps.Copy(out, in)
	return out
}

func strArg(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func rawStrArg(args map[string]any, key string) (string, bool) {
	v, ok := args[key]
	if !ok || v == nil {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

func intArg(args map[string]any, key string) (int, bool) {
	v, ok := args[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	case string:
		i, err := strconv.Atoi(strings.TrimSpace(n))
		return i, err == nil
	default:
		return 0, false
	}
}

func uint64Arg(args map[string]any, key string) (uint64, bool) {
	v, ok := args[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case uint64:
		return n, true
	case int:
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	case int64:
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	case float64:
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	case string:
		u, err := strconv.ParseUint(strings.TrimSpace(n), 10, 64)
		return u, err == nil
	default:
		return 0, false
	}
}

func floatArg(args map[string]any, key string) (float64, bool) {
	v, ok := args[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func boolArg(args map[string]any, key string, fallback bool) bool {
	if b, ok := rawBoolArg(args, key); ok {
		return b
	}
	return fallback
}

func rawBoolArg(args map[string]any, key string) (bool, bool) {
	v, ok := args[key]
	if !ok || v == nil {
		return false, false
	}
	switch b := v.(type) {
	case bool:
		return b, true
	case float64:
		return b != 0, true
	case int:
		return b != 0, true
	default:
		return false, false
	}
}

func stringifyValue(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case bool:
		return strconv.FormatBool(val)
	case float64:
		if val == math.Trunc(val) {
			return strconv.FormatInt(int64(val), 10)
		}
		return strconv.FormatFloat(val, 'f', -1, 64)
	case int:
		return strconv.Itoa(val)
	case int64:
		return strconv.FormatInt(val, 10)
	default:
		return fmt.Sprintf("%v", val)
	}
}
