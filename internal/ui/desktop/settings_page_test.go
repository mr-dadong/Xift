package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/mr-dadong/Xift/internal/ipc"
	"github.com/mr-dadong/Xift/internal/ui/settings"
	"github.com/mr-dadong/Xift/internal/version"
)

// fakeSettingsStore is an in-memory SettingsStore for tests.
type fakeSettingsStore struct {
	loaded      settings.Settings
	source      settings.Source
	loadErr     error
	saveErr     error
	saved       []settings.Settings
	saveDirSeen string
}

func (f *fakeSettingsStore) Load(string) (settings.Settings, settings.Source, error) {
	return f.loaded, f.source, f.loadErr
}

func (f *fakeSettingsStore) Save(dir string, s settings.Settings) error {
	f.saveDirSeen = dir
	if f.saveErr != nil {
		return f.saveErr
	}
	f.saved = append(f.saved, s)
	return nil
}

func (f *fakeSettingsStore) Update(dir string, mutate func(*settings.Settings) error) error {
	f.saveDirSeen = dir
	s := f.loaded
	if err := mutate(&s); err != nil {
		return err
	}
	return f.Save(dir, s)
}

// fakeHotkeyBinder records bind attempts and can reject them.
type fakeHotkeyBinder struct {
	current string
	reject  map[string]error
	bound   []string
}

func (f *fakeHotkeyBinder) Bind(acc string) error {
	if err, ok := f.reject[acc]; ok {
		return err
	}
	f.current = acc
	f.bound = append(f.bound, acc)
	return nil
}

func (f *fakeHotkeyBinder) Current() string { return f.current }

func newTestAppForSettings(t *testing.T) *App {
	t.Helper()
	host := &fakeWindowHost{}
	app := NewApp(AppConfig{
		Host:      host,
		IdleDelay: 24 * 3600 * 1e9,
	})
	t.Cleanup(app.Quit)
	return app
}

func TestLoadSettingsAppliesPersistedHotkey(t *testing.T) {
	app := newTestAppForSettings(t)
	store := &fakeSettingsStore{
		loaded: settings.Settings{Hotkey: "Alt+/"},
		source: settings.SourceFile,
	}
	binder := &fakeHotkeyBinder{}

	app.LoadSettings("C:/data", store, binder)

	if got := app.CurrentHotkey(); got != "Alt+/" {
		t.Errorf("current hotkey = %q, want Alt+/", got)
	}
	if len(binder.bound) != 1 || binder.bound[0] != "Alt+/" {
		t.Errorf("binder bound %v, want [Alt+/]", binder.bound)
	}
}

func TestLoadSettingsFallsBackOnCorruptFile(t *testing.T) {
	app := newTestAppForSettings(t)
	store := &fakeSettingsStore{
		loaded:  settings.Settings{Hotkey: settings.DefaultHotkey},
		source:  settings.SourceCorrupt,
		loadErr: errors.New("bad json"),
	}
	binder := &fakeHotkeyBinder{}

	app.LoadSettings("C:/data", store, binder)

	if got := app.CurrentHotkey(); got != settings.DefaultHotkey {
		t.Errorf("current hotkey = %q, want default", got)
	}
	view := app.SettingsView()
	if view.Source != "corrupt" {
		t.Errorf("source = %q, want corrupt", view.Source)
	}
}

func TestSaveHotkeyRejectsInvalidAndKeepsOldBinding(t *testing.T) {
	app := newTestAppForSettings(t)
	store := &fakeSettingsStore{loaded: settings.Settings{Hotkey: "Alt+/"}, source: settings.SourceFile}
	binder := &fakeHotkeyBinder{}
	app.LoadSettings("C:/data", store, binder)
	app.ToggleSettings()

	app.applyHotkeySetting("Ctrl+Alt") // no main key

	if got := app.CurrentHotkey(); got != "Alt+/" {
		t.Errorf("invalid input changed the binding to %q", got)
	}
	if len(store.saved) != 0 {
		t.Errorf("invalid input was persisted: %v", store.saved)
	}
	view := app.SettingsView()
	if view.StatusOK {
		t.Error("invalid input reported success")
	}
	if view.Status == "" {
		t.Error("invalid input produced no status message")
	}
}

func TestSaveHotkeyKeepsBindingWhenOsRejects(t *testing.T) {
	app := newTestAppForSettings(t)
	store := &fakeSettingsStore{loaded: settings.Settings{Hotkey: "Alt+/"}, source: settings.SourceFile}
	binder := &fakeHotkeyBinder{reject: map[string]error{"Ctrl+F1": errors.New("already registered")}}
	app.LoadSettings("C:/data", store, binder)
	app.ToggleSettings()

	app.applyHotkeySetting("Ctrl+F1")

	if got := app.CurrentHotkey(); got != "Alt+/" {
		t.Errorf("rejected binding replaced the working one: %q", got)
	}
	if len(store.saved) != 0 {
		t.Errorf("rejected binding was persisted: %v", store.saved)
	}
	if view := app.SettingsView(); view.StatusOK || view.Status == "" {
		t.Errorf("rejection not reported: %+v", view)
	}
}

func TestSaveHotkeyAppliesAndPersists(t *testing.T) {
	app := newTestAppForSettings(t)
	store := &fakeSettingsStore{loaded: settings.Settings{Hotkey: settings.DefaultHotkey}, source: settings.SourceFile}
	binder := &fakeHotkeyBinder{}
	app.LoadSettings("C:/data", store, binder)
	app.ToggleSettings()

	app.applyHotkeySetting("ctrl+shift+f")

	if got := app.CurrentHotkey(); got != "Ctrl+Shift+F" {
		t.Errorf("current hotkey = %q, want canonical Ctrl+Shift+F", got)
	}
	if len(store.saved) != 1 || store.saved[0].Hotkey != "Ctrl+Shift+F" {
		t.Errorf("persisted %v, want Ctrl+Shift+F", store.saved)
	}
}

func TestSaveHotkeyReportsPersistenceFailureButKeepsBinding(t *testing.T) {
	app := newTestAppForSettings(t)
	store := &fakeSettingsStore{
		loaded:  settings.Settings{Hotkey: settings.DefaultHotkey},
		source:  settings.SourceFile,
		saveErr: errors.New("read-only directory"),
	}
	binder := &fakeHotkeyBinder{}
	app.LoadSettings("C:/data", store, binder)
	app.ToggleSettings()

	app.applyHotkeySetting("Alt+K")

	if got := app.CurrentHotkey(); got != "Alt+K" {
		t.Errorf("binding not applied despite save failure: %q", got)
	}
	if view := app.SettingsView(); view.StatusOK {
		t.Error("save failure reported success")
	}
}

func TestToggleSettingsTogglesAndResetsStatus(t *testing.T) {
	app := newTestAppForSettings(t)
	if app.SettingsOpen() {
		t.Fatal("settings open before toggling")
	}
	app.SetSettingsStatus("boom", false)
	app.ToggleSettings()
	if !app.SettingsOpen() {
		t.Fatal("settings did not open")
	}
	if app.SettingsView().Status != "" {
		t.Error("opening settings kept a stale status message")
	}
	app.ToggleSettings()
	if app.SettingsOpen() {
		t.Fatal("settings did not close")
	}
}

func TestSettingsSectionDefaultsToGeneralAndRoundTrips(t *testing.T) {
	app := newTestAppForSettings(t)

	if got := app.SettingsSection(); got != "general" {
		t.Errorf("default section = %q, want general", got)
	}

	app.SetSettingsSection("about")
	if got := app.SettingsSection(); got != "about" {
		t.Errorf("section after set = %q, want about", got)
	}
}

func TestToggleSettingsKeepsSectionAndTypedHotkey(t *testing.T) {
	app := newTestAppForSettings(t)
	store := &fakeSettingsStore{loaded: settings.Settings{Hotkey: settings.DefaultHotkey}, source: settings.SourceFile}
	app.LoadSettings("C:/data", store, &fakeHotkeyBinder{})

	app.SetSettingsSection("index")
	app.ToggleSettings()
	if got := app.SettingsSection(); got != "index" {
		t.Errorf("opening the modal changed the section to %q", got)
	}
	app.mu.Lock()
	app.settingsBuf = "Alt+K"
	app.mu.Unlock()
	app.ToggleSettings() // close

	app.ToggleSettings() // reopen
	if got := app.SettingsSection(); got != "index" {
		t.Errorf("reopening the modal reset the section to %q, want index", got)
	}
	app.mu.Lock()
	buf := app.settingsBuf
	app.mu.Unlock()
	if buf != "Alt+K" {
		t.Errorf("typed hotkey lost across close/open: %q", buf)
	}
}

func TestSettingsModalOverlaysSearchResults(t *testing.T) {
	rows := []ipc.ViewportRow{
		{NodeID: 1, Name: "报告_1.pdf", Path: `C:\docs\报告_1.pdf`},
	}
	app, _, _, _ := newTestAppWithRows(t, rows)
	app.ShowMain()
	app.SetQueryInput("报告")
	tt := ui.NewTester(app.renderView, 900, 560)
	tt.Frame()
	waitForCondition(t, 2*time.Second, func() bool {
		return len(app.SearchSnapshot().Rows) == 1
	})
	tt.Frame()

	app.ToggleSettings()
	tt.Frame()

	if !tt.HasText("全局唤起快捷键") {
		t.Fatalf("settings modal did not render the hotkey form, texts=%v", tt.Texts())
	}
	if !tt.HasText("报告_1.pdf") {
		t.Fatalf("settings modal replaced the search results instead of covering them, texts=%v", tt.Texts())
	}
}

func TestSettingsEscapeClosesModalWithoutHidingWindow(t *testing.T) {
	app, host, _, _ := newTestAppWithRows(t, nil)
	app.ShowMain()
	tt := ui.NewTester(app.renderView, 900, 560)
	tt.Frame()

	app.ToggleSettings()
	tt.Frame()
	if !app.SettingsOpen() {
		t.Fatal("settings did not open")
	}

	hideBefore := host.hideCalls
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	if app.SettingsOpen() {
		t.Error("Escape did not close the settings modal")
	}
	if host.hideCalls != hideBefore {
		t.Errorf("Escape hid the window instead of only closing settings: hideCalls %d -> %d", hideBefore, host.hideCalls)
	}
	if app.ActiveMode() != ModeMain {
		t.Errorf("window mode after Escape = %v, want ModeMain", app.ActiveMode())
	}
}

// TestEscapeAfterSettingsClosedStillShowsWindow pins that closing the
// settings modal with Escape does not arm the same key to hide the window:
// the next Escape, with the modal gone, must leave the window visible too.
func TestEscapeAfterSettingsClosedStillShowsWindow(t *testing.T) {
	app, host, _, _ := newTestAppWithRows(t, nil)
	app.ShowMain()
	tt := ui.NewTester(app.renderView, 900, 560)
	tt.Frame()

	app.ToggleSettings()
	tt.Frame()
	if !app.SettingsOpen() {
		t.Fatal("settings did not open")
	}

	hideBefore := host.hideCalls
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if app.SettingsOpen() {
		t.Fatal("the first Escape did not close the settings modal")
	}

	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	if host.hideCalls != hideBefore {
		t.Errorf("Escape after closing settings hid the window: hideCalls %d -> %d", hideBefore, host.hideCalls)
	}
	if app.ActiveMode() != ModeMain {
		t.Errorf("window mode after Escape = %v, want ModeMain", app.ActiveMode())
	}
}

func TestSettingsModalSuppressesBackgroundShortcuts(t *testing.T) {
	rows := []ipc.ViewportRow{
		{NodeID: 1, Name: "报告_1.pdf", Path: `C:\docs\报告_1.pdf`},
		{NodeID: 2, Name: "报告_2.pdf", Path: `C:\docs\报告_2.pdf`},
	}
	app, _, _, _ := newTestAppWithRows(t, rows)
	app.ShowMain()
	app.SetQueryInput("报告")
	tt := ui.NewTester(app.renderView, 900, 560)
	tt.Frame()
	waitForCondition(t, 2*time.Second, func() bool {
		return len(app.SearchSnapshot().Rows) == 2
	})
	tt.Frame()

	app.SelectRow(0)
	tt.Frame()
	previewBefore := app.PreviewOpen()
	selectedBefore := app.SelectedIndex()

	app.ToggleSettings()
	tt.Frame()
	for i := 0; i < 3; i++ {
		tt.Key(0, ui.KeyDown)
		tt.Frame()
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()

	if got := app.SelectedIndex(); got != selectedBefore {
		t.Errorf("background selection moved while settings showed: %d -> %d", selectedBefore, got)
	}
	if app.PreviewOpen() != previewBefore {
		t.Errorf("Tab toggled the preview while settings showed")
	}
}

func TestSettingsNavigationSwitchesSectionAndHighlights(t *testing.T) {
	app := newTestAppForSettings(t)
	app.ShowMain()
	tt := ui.NewTester(app.renderView, 900, 560)
	tt.Frame()
	app.ToggleSettings()
	tt.Frame()

	for _, label := range []string{"通用", "索引", "关于"} {
		if !tt.HasText(label) {
			t.Fatalf("settings nav is missing %q, texts=%v", label, tt.Texts())
		}
	}

	if err := tt.Click("关于"); err != nil {
		t.Fatalf("clicking the About item failed: %v", err)
	}
	tt.Frame()
	if got := app.SettingsSection(); got != "about" {
		t.Errorf("section = %q, want about", got)
	}
	if !app.SettingsOpen() {
		t.Error("switching sections closed the modal")
	}
	if !tt.HasText("构建时间") {
		t.Errorf("About detail did not render, texts=%v", tt.Texts())
	}
	if tt.HasText("全局唤起快捷键") {
		t.Error("general form still rendered while the About section was active")
	}
}

func TestSettingsKeepsTypedHotkeyAcrossSectionSwitches(t *testing.T) {
	app := newTestAppForSettings(t)
	app.ShowMain()
	app.ToggleSettings()
	tt := ui.NewTester(app.renderView, 900, 560)
	tt.Frame()
	tt.Frame()

	app.mu.Lock()
	app.settingsBuf = "Alt+K"
	app.mu.Unlock()
	tt.Frame()

	if err := tt.Click("关于"); err != nil {
		t.Fatalf("clicking About: %v", err)
	}
	tt.Frame()
	if err := tt.Click("通用"); err != nil {
		t.Fatalf("clicking General: %v", err)
	}
	tt.Frame()

	app.mu.Lock()
	buf := app.settingsBuf
	app.mu.Unlock()
	if buf != "Alt+K" {
		t.Errorf("typed hotkey lost across section switches: %q", buf)
	}
	if !tt.HasText("全局唤起快捷键") {
		t.Error("general form did not come back")
	}
}

func TestSettingsAboutSectionShowsBuildIdentity(t *testing.T) {
	oldV, oldC, oldD := version.Version, version.Commit, version.BuildDate
	version.Version, version.Commit, version.BuildDate = "0.2.0", "569a034", "2026-11-30T06:26:47Z"
	t.Cleanup(func() { version.Version, version.Commit, version.BuildDate = oldV, oldC, oldD })

	app := newTestAppForSettings(t)
	app.ShowMain()
	app.ToggleSettings()
	app.SetSettingsSection("about")
	tt := ui.NewTester(app.renderView, 900, 560)
	tt.Frame()
	tt.Frame()

	for _, want := range []string{"Xift", "0.2.0", "569a034", "2026-11-30T06:26:47Z"} {
		if !tt.HasText(want) {
			t.Errorf("About section is missing %q, texts=%v", want, tt.Texts())
		}
	}
}

func TestSettingsIndexSectionShowsReadOnlyDiagnostics(t *testing.T) {
	app := newTestAppForSettings(t)
	app.ShowMain()
	app.ToggleSettings()
	app.SetSettingsSection("index")
	tt := ui.NewTester(app.renderView, 900, 560)
	tt.Frame()
	tt.Frame()

	if !tt.HasText("数据目录") {
		t.Errorf("index section is missing the data directory row, texts=%v", tt.Texts())
	}
	if !tt.HasText("索引状态") {
		t.Errorf("index section is missing the index state row")
	}
	// 未连接/无命中时必须是明确的「暂无」，不能是伪造数字。
	if !tt.HasText("暂无") {
		t.Errorf("index section did not show an explicit empty state, texts=%v", tt.Texts())
	}
	// 只读：不该出现任何写操作文案。
	for _, forbidden := range []string{"保存", "恢复默认"} {
		if tt.HasText(forbidden) {
			t.Errorf("index section offered the write action %q", forbidden)
		}
	}
}

func TestSettingsIndexSectionNeverInventsNumbers(t *testing.T) {
	app := newTestAppForSettings(t)
	app.ShowMain()
	tt := ui.NewTester(app.renderView, 900, 560)
	tt.Frame()
	app.ToggleSettings()
	app.SetSettingsSection("index")
	tt.Frame()
	tt.Frame()

	// 没有连接任何 Daemon：已索引与命中统计都必须明确为空。
	if tt.HasText("12,000") || tt.HasText("12000") {
		t.Fatalf("index section invented an index size, texts=%v", tt.Texts())
	}
	if !tt.HasText("未连接") && !tt.HasText("已完成") {
		t.Errorf("index state is neither connected nor explicitly disconnected, texts=%v", tt.Texts())
	}
}

func TestSettingsIndexSectionReportsDisconnectedWhenNoDaemon(t *testing.T) {
	app := newTestAppForSettings(t)
	app.ShowMain()
	app.ToggleSettings()
	app.SetSettingsSection("index")
	tt := ui.NewTester(app.renderView, 900, 560)
	tt.Frame()
	tt.Frame()

	snap := app.SearchSnapshot()
	if !snap.Disconnected && snap.IndexDone {
		t.Skip("a daemon is reachable in this environment")
	}
	if !tt.HasText("未连接") {
		t.Fatalf("index state did not report the missing daemon, texts=%v", tt.Texts())
	}
}

func TestSettingsButtonOpensAndBackdropCloses(t *testing.T) {
	app, _, _, _ := newTestAppWithRows(t, nil)
	app.ShowMain()
	tt := ui.NewTester(app.renderView, 900, 560)
	tt.Frame()

	if err := tt.Click("设置"); err != nil {
		t.Fatalf("clicking the settings button: %v", err)
	}
	tt.Frame()
	if !app.SettingsOpen() {
		t.Fatalf("settings did not open from the toolbar button")
	}
	if !tt.HasText("全局唤起快捷键") {
		t.Fatalf("settings modal content missing after opening, texts=%v", tt.Texts())
	}

	// 点击遮罩角落关闭。
	tt.ClickAt(4, 4)
	tt.Frame()
	if app.SettingsOpen() {
		t.Error("clicking the backdrop did not close the settings modal")
	}
	if app.ActiveMode() != ModeMain {
		t.Errorf("closing the modal changed the window mode to %v", app.ActiveMode())
	}
}

func TestSettingsReopenShowsLastSection(t *testing.T) {
	app, _, _, _ := newTestAppWithRows(t, nil)
	app.ShowMain()
	tt := ui.NewTester(app.renderView, 900, 560)
	tt.Frame()

	if err := tt.Click("设置"); err != nil {
		t.Fatalf("opening settings: %v", err)
	}
	tt.Frame()
	if err := tt.Click("索引"); err != nil {
		t.Fatalf("clicking Index: %v", err)
	}
	tt.Frame()

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if app.SettingsOpen() {
		t.Fatal("Escape did not close settings")
	}

	if err := tt.Click("设置"); err != nil {
		t.Fatalf("reopening settings: %v", err)
	}
	tt.Frame()
	if got := app.SettingsSection(); got != "index" {
		t.Errorf("reopened on section %q, want index", got)
	}
	if !tt.HasText("数据目录") {
		t.Errorf("reopened modal did not show the Index detail, texts=%v", tt.Texts())
	}
}

func TestSettingsModalGeometryCentersPanelOverBackdrop(t *testing.T) {
	app := newTestAppForSettings(t)
	app.ShowMain()
	app.ToggleSettings()

	const w, h = 1120, 720
	tt := ui.NewTester(app.renderView, w, h)
	tt.Frame()
	tt.Frame()

	// 「通用」只在模态框左栏出现，用它定位面板。
	nav, ok := tt.Find("通用")
	if !ok {
		t.Fatalf("settings navigation not found, texts=%v", tt.Texts())
	}
	// 面板宽 660、居中：左栏文字起点应在窗口左侧 1/4 到 1/2 之间，
	// 远离两端；贴边或跑到右下角都说明面板没有居中。
	if nav.X < w*0.18 || nav.X > w*0.50 {
		t.Errorf("settings navigation is not inside a centered panel: x=%.1f (want %.0f..%.0f) in %d", nav.X, w*0.18, w*0.50, w)
	}
	if nav.Y < h*0.10 || nav.Y > h*0.60 {
		t.Errorf("settings navigation is not vertically inside the panel: y=%.1f in %d", nav.Y, h)
	}

	app.ToggleSettings()
	tt.Frame()
	if _, ok := tt.Find("通用"); ok {
		t.Error("settings navigation still present after closing the modal")
	}
}

// TestIndexPresenceSettingsDoneState verifies the completed index reports its
// real size, elapsed time, workers and per-volume modes instead of 暂无.
func TestIndexPresenceSettingsDoneState(t *testing.T) {
	app := newIndexingApp(t, func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{
			Scanning:     false,
			Done:         true,
			IndexedNodes: 505869,
			ElapsedMS:    12234,
			Workers:      8,
			Volumes: []ipc.VolumeScanStatus{
				{Root: `C:\`, Mode: "batch"},
				{Root: `D:\`, Mode: "batch", Reason: "no_privilege"},
				{Root: `E:\`, Mode: "fallback"},
			},
		})
	}, nil)
	app.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool { return app.SearchSnapshot().IndexDone })

	app.ToggleSettings()
	app.SetSettingsSection(SettingsSectionIndex)
	tester := ui.NewTester(app.renderView, 900, 560)
	tester.Frame()
	tester.Frame()

	for _, want := range []string{"505,869 项", "上次扫描", "12.2 秒", "后台并发", "8", "扫描卷", "C: batch | D: batch (no_privilege) | E: fallback"} {
		if !tester.HasText(want) {
			t.Fatalf("texts = %v, want %q in the index section", tester.Texts(), want)
		}
	}
}

// TestIndexPresenceSettingsDegradesWithoutOptionalFields verifies missing
// optional fields only omit their rows.
func TestIndexPresenceSettingsDegradesWithoutOptionalFields(t *testing.T) {
	app := newIndexingApp(t, func(context.Context, string, []byte) ([]byte, error) {
		return json.Marshal(ipc.IndexStatus{Scanning: false, Done: true, IndexedNodes: 500})
	}, nil)
	app.ShowMain()
	waitForCondition(t, 2*time.Second, func() bool { return app.SearchSnapshot().IndexDone })

	app.ToggleSettings()
	app.SetSettingsSection(SettingsSectionIndex)
	tester := ui.NewTester(app.renderView, 900, 560)
	tester.Frame()
	tester.Frame()

	if !tester.HasText("500 项") {
		t.Fatalf("texts = %v, want the index size row", tester.Texts())
	}
	for _, absent := range []string{"上次扫描", "后台并发", "扫描卷"} {
		if tester.HasText(absent) {
			t.Fatalf("texts = %v, row %q must be omitted without the optional field", tester.Texts(), absent)
		}
	}
}

func TestSettingsCloseButtonClosesModalWithoutHidingWindow(t *testing.T) {
	app, host, _, _ := newTestAppWithRows(t, nil)
	app.ShowMain()
	tt := ui.NewTester(app.renderView, 900, 560)
	tt.Frame()

	app.ToggleSettings()
	tt.Frame()
	if !app.SettingsOpen() {
		t.Fatal("settings did not open")
	}
	if !tt.HasText("关闭设置") {
		t.Fatalf("settings modal shows no visible close control, texts=%v", tt.Texts())
	}

	hideBefore := host.hideCalls
	if err := tt.Click("关闭设置"); err != nil {
		t.Fatalf("clicking the close button: %v", err)
	}
	tt.Frame()

	if app.SettingsOpen() {
		t.Error("the close button did not close the settings modal")
	}
	if host.hideCalls != hideBefore {
		t.Errorf("the close button hid the window: hideCalls %d -> %d", hideBefore, host.hideCalls)
	}
	if app.ActiveMode() != ModeMain {
		t.Errorf("window mode after closing = %v, want ModeMain", app.ActiveMode())
	}
}

// TestFormatVolumeScansMFTTier pins the display of the new `mft` tier: the
// settings page prints the mode verbatim, so a new tier needs no mapping but
// must not be swallowed or relabelled.
func TestFormatVolumeScansMFTTier(t *testing.T) {
	got := formatVolumeScans([]ipc.VolumeScanStatus{
		{Root: `C:\`, Mode: "journal"},
		{Root: `D:\`, Mode: "mft", Reason: "journal_inactive"},
		{Root: `E:\`, Mode: "batch", Reason: "no_privilege"},
	})
	for _, want := range []string{"C: journal", "D: mft (journal_inactive)", "E: batch (no_privilege)"} {
		if !strings.Contains(got, want) {
			t.Fatalf("formatVolumeScans = %q, missing %q", got, want)
		}
	}
}
