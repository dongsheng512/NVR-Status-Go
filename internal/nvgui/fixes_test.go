package nvgui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nvrstatus/internal/model"
)

func TestCorruptProfilesShowsStartupWarning(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NVRSTATUS_DATA_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte("{not valid json"), 0o600); err != nil {
		t.Fatal(err)
	}
	app := New()
	if got := app.startupErr.Peek(); got == "" {
		t.Fatal("expected startupErr to surface corrupt profiles.json warning")
	}
}

func TestSaveProfilePreservesDefault(t *testing.T) {
	app := newTestApp(t)
	prof, err := app.store.GetProfile(app.profile.Peek())
	if err != nil {
		t.Fatal(err)
	}
	prof.Default = 2
	if err := app.store.UpdateProfile(prof.Name, prof); err != nil {
		t.Fatal(err)
	}
	app.applyProfile(prof.Name)
	app.noSearch.Set(true)
	app.saveProfile()

	reloaded, err := app.store.GetProfile(prof.Name)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Default != 2 {
		t.Fatalf("Default = %d, want 2", reloaded.Default)
	}
}

func TestLogBatchingOrderCapAndClear(t *testing.T) {
	app := newTestApp(t)
	for i := 0; i < 10; i++ {
		app.logFromWorker(fmt.Sprintf("worker-%d", i), "info")
	}
	if len(app.logs.Peek()) != 0 {
		t.Fatalf("expected worker logs to be buffered, got %d immediately", len(app.logs.Peek()))
	}
	// UI logf drains buffered worker logs in chronological order.
	app.logf("ui-after-workers", "step")
	logs := app.logs.Peek()
	if len(logs) != 11 {
		t.Fatalf("len(logs) = %d, want 11", len(logs))
	}
	if logs[0].Text != "worker-0" || logs[9].Text != "worker-9" || logs[10].Text != "ui-after-workers" {
		t.Fatalf("unexpected log order: first=%q mid=%q last=%q", logs[0].Text, logs[9].Text, logs[10].Text)
	}

	// Clearing discards both displayed and buffered worker lines.
	app.logFromWorker("pending-before-clear", "info")
	app.clearLogs()
	app.flushLogsSync()
	if len(app.logs.Peek()) != 0 {
		t.Fatalf("expected empty logs after clearLogs, got %d", len(app.logs.Peek()))
	}

	// Cap at maxLogLines.
	batch := make([]logLine, maxLogLines+25)
	for i := range batch {
		batch[i] = logLine{ID: i + 1, Text: fmt.Sprintf("line-%d", i), Level: "info"}
	}
	app.appendLogs(batch)
	capped := app.logs.Peek()
	if len(capped) != maxLogLines {
		t.Fatalf("len(capped) = %d, want %d", len(capped), maxLogLines)
	}
	if capped[0].Text != "line-25" || capped[len(capped)-1].Text != fmt.Sprintf("line-%d", maxLogLines+24) {
		t.Fatalf("unexpected cap window: first=%q last=%q", capped[0].Text, capped[len(capped)-1].Text)
	}
}

func TestLogScrollToEndButtonAndCleanup(t *testing.T) {
	app := newTestApp(t)
	for i := 0; i < 400; i++ {
		app.logf(fmt.Sprintf("line %d", i), "info")
	}
	tt := ui.NewTester(app.View, 1000, 700)
	t.Cleanup(tt.Close)
	tt.Frame()

	if app.logList == nil {
		t.Fatal("logList was not mounted")
	}
	if tt.HasText("回到底部") {
		t.Fatal("回到底部 should be hidden while at end")
	}
	if !app.logList.ScrollBy(-200) {
		t.Fatal("expected log list to scroll up")
	}
	tt.Frame()
	if !tt.HasText("回到底部") {
		t.Fatal("expected 回到底部 button after scrolling up on pre-populated log")
	}
	app.logExpanded.Set(false)
	tt.Frame()
	if app.logList != nil {
		t.Fatal("expected logList to be cleared on collapse cleanup")
	}
	assertCleanReactivity(t, tt)
}

func TestSettingsDebounceAtomicAndClearLayout(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NVRSTATUS_DATA_DIR", dir)
	app := New()
	app.tableLayout.Set(ui.TableLayout{Order: []string{"channel", "name"}, Widths: map[string]float32{"name": 200}})
	app.SaveSettings()

	// Verify file permissions on Unix and no leftover temp files.
	stPath := filepath.Join(dir, "ui_settings.json")
	if runtime.GOOS != "windows" {
		info, err := os.Stat(stPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("ui_settings.json mode = %o, want 0600", info.Mode().Perm())
		}
	}
	if temps, _ := filepath.Glob(filepath.Join(dir, ".ui-settings-*.tmp")); len(temps) != 0 {
		t.Fatalf("leftover temp files: %v", temps)
	}

	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	tt.Frame()

	// Rapid sideWidth changes should be debounced instead of writing immediately.
	app.sideWidth.Set(360)
	app.sideWidth.Set(380)
	app.sideWidth.Set(410)
	tt.Frame()
	raw, err := os.ReadFile(stPath)
	if err != nil {
		t.Fatal(err)
	}
	var before Settings
	if err := json.Unmarshal(raw, &before); err != nil {
		t.Fatal(err)
	}
	if before.SideWidth == 410 {
		t.Fatal("expected saveSettings to be debounced")
	}

	// Clearing tableLayout should clear persisted ColumnsOrder/ColumnsWidth once flushed.
	app.tableLayout.Set(ui.TableLayout{})
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	raw, err = os.ReadFile(stPath)
	if err != nil {
		t.Fatal(err)
	}
	var after Settings
	if err := json.Unmarshal(raw, &after); err != nil {
		t.Fatal(err)
	}
	if after.SideWidth != 410 {
		t.Fatalf("after.SideWidth = %v, want 410", after.SideWidth)
	}
	if len(after.ColumnsOrder) != 0 || len(after.ColumnsWidth) != 0 {
		t.Fatalf("expected cleared layout, got order=%v widths=%v", after.ColumnsOrder, after.ColumnsWidth)
	}
	assertCleanReactivity(t, tt)
}

func TestApplyRecordUpdatesMatchesByTrackAndChannel(t *testing.T) {
	app := newTestApp(t)
	rep := model.Report{
		Records: []model.Record{
			{TrackID: "101", Channel: "1", Name: "主码流", VideoProbe: model.StatusUnknown},
			{TrackID: "102", Channel: "1", Name: "子码流", VideoProbe: model.StatusUnknown},
		},
	}
	updated := []model.Record{
		{TrackID: "101", Channel: "1", Name: "主码流", VideoProbe: model.StatusOK},
	}
	next := app.applyRecordUpdates(rep, updated)
	if next.Records[0].VideoProbe != model.StatusOK {
		t.Fatalf("track 101 not updated: %+v", next.Records[0])
	}
	if next.Records[1].VideoProbe != model.StatusUnknown {
		t.Fatalf("track 102 should not be overwritten by track 101: %+v", next.Records[1])
	}
}

func TestApplyProfileCancelsActiveScan(t *testing.T) {
	app := newTestApp(t)
	cancelled := false
	app.scanMu.Lock()
	oldSeq := app.scanSeq
	app.scanDone = make(chan struct{})
	app.cancelScan = func() { cancelled = true }
	app.scanMu.Unlock()
	app.scanning.Set(true)
	app.warnExpanded.Set(true)

	app.applyProfile(app.profile.Peek())
	if !cancelled {
		t.Fatal("expected applyProfile to cancel active scan")
	}
	if app.currentScanSeq() <= oldSeq {
		t.Fatal("expected applyProfile to advance scanSeq")
	}
	if app.scanning.Peek() {
		t.Fatal("expected scanning to be false after applyProfile")
	}
	if app.warnExpanded.Peek() {
		t.Fatal("expected warnExpanded to reset on applyProfile")
	}
	select {
	case <-app.ScanDone():
	default:
		t.Fatal("expected ScanDone channel to be closed")
	}
}

func TestStatusColorAndRecordDetailSummary(t *testing.T) {
	if got := statusColor("失败"); got != s.Palette.Danger {
		t.Fatalf("statusColor(失败) = %v, want Danger", got)
	}
	if got := statusColor("未确认"); got != s.Palette.Warning {
		t.Fatalf("statusColor(未确认) = %v, want Warning", got)
	}
	r := model.Record{
		VideoProbe:  model.StatusSkip,
		AudioProbe:  model.StatusSkip,
		ProbeDetail: "已跳过抽检",
		Resolution:  "1920x1080",
	}
	if got := recordDetailSummary(r, true); got != "1920x1080" || strings.Contains(got, "跳过") {
		t.Fatalf("recordDetailSummary treated 跳过 as probe warning: %q", got)
	}
}
