package nvgui

import (
	"fmt"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"nvrstatus/internal/history"
	"nvrstatus/internal/model"
)

func newTestApp(t *testing.T) *App {
	t.Helper()
	t.Setenv("NVRSTATUS_DATA_DIR", t.TempDir())
	return New()
}

func assertCleanReactivity(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Errorf("owned signal writes: %v", w)
	}
	if s := tt.StaticEffects(); len(s) > 0 {
		t.Errorf("static effects: %v", s)
	}
}

func pumpUntil(t *testing.T, tt *ui.Tester, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		tt.Frame()
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for async UI condition")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func targetLabelPeek(a *App) string {
	devs := a.devices.Peek()
	t := a.target.Peek()
	if t == "" || t == allDevices {
		return fmt.Sprintf("%s（%d 台）  ▾", allDevices, len(devs))
	}
	for i, d := range devs {
		if deviceName(d, i) == t {
			return fmt.Sprintf("%s · %s  ▾", t, d.IP)
		}
	}
	return t + "  ▾"
}

func chooseTarget(t *testing.T, app *App, tt *ui.Tester, item string) {
	t.Helper()
	if err := tt.Click(targetLabelPeek(app)); err != nil {
		t.Fatalf("open device menu: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem(item); err != nil {
		t.Fatalf("choose %q (menu=%v): %v", item, tt.Menu(), err)
	}
	tt.Frame()
}

func TestEmptyState(t *testing.T) {
	app := newTestApp(t)
	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	if !tt.HasText("NVR Status") {
		t.Fatal("missing title")
	}
	if !tt.HasText("还没有巡检结果") {
		t.Fatal("missing empty state")
	}
	assertCleanReactivity(t, tt)
}

func TestTableShowsRecords(t *testing.T) {
	yes := true
	app := newTestApp(t)
	app.report.Set(&model.Report{
		DeviceName: "NVR-A",
		Health: model.HealthSummary{Status: model.StatusWarn, Stats: model.HealthStats{
			ChannelTotal: 1, Online: 1, CameraTotal: 1, RecordingOK: 1,
		}},
		Records: []model.Record{{
			Channel: "1", Name: "前门", Online: "true", RecordingEnabled: &yes,
			RecordingMode: "连续录像", DiskStatus: model.StatusOK, RecordingOK: model.StatusOK,
			VideoProbe: model.StatusOK, AudioProbe: model.StatusOK,
		}},
	})
	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	if !tt.HasText("前门") {
		t.Fatalf("table missing record name; texts=%v", tt.Texts())
	}
	if !tt.HasText("摄像头在线") || !tt.HasText("硬盘") {
		t.Fatalf("missing metrics; texts=%v", tt.Texts())
	}
	assertCleanReactivity(t, tt)
}

func TestAddDevicePersists(t *testing.T) {
	app := newTestApp(t)
	before := len(app.devices.Peek())
	app.beginAddDevice()
	app.draftName.Set("NVR-Test")
	app.draftIP.Set("192.0.2.50")
	app.draftPort.Set("8000")
	app.draftUser.Set("admin")
	app.draftPass.Set("secret")
	app.commitDeviceForm()
	devs := app.devices.Peek()
	if len(devs) != before+1 {
		t.Fatalf("devices = %d", len(devs))
	}
	last := devs[len(devs)-1]
	if last.Name != "NVR-Test" || last.IP != "192.0.2.50" || last.Port != 8000 {
		t.Fatalf("device = %+v", last)
	}
}

func TestNoSearchOptionIsAppliedAndPersisted(t *testing.T) {
	app := newTestApp(t)
	if app.profile.Peek() == "" {
		t.Fatal("no active profile")
	}
	app.noSearch.Set(true)
	if !app.options().NoSearch {
		t.Fatal("options() dropped NoSearch: scan would still run CMSearch")
	}
	app.saveProfile()
	prof, err := app.store.GetProfile(app.profile.Peek())
	if err != nil {
		t.Fatalf("GetProfile: %v", err)
	}
	if !prof.ScanOptions.NoSearch {
		t.Fatal("saved profile dropped NoSearch: setting is lost on restart")
	}

	app.noSearch.Set(false)
	app.saveProfile()
	prof, err = app.store.GetProfile(app.profile.Peek())
	if err != nil {
		t.Fatalf("GetProfile: %v", err)
	}
	if prof.ScanOptions.NoSearch {
		t.Fatal("saved profile kept NoSearch after unchecking")
	}
}

func TestProfileCreateAndSwitch(t *testing.T) {
	app := newTestApp(t)
	app.beginNewProfile()
	app.profileDraft.Set("测试档案")
	app.commitProfileDialog()
	if app.profile.Peek() != "测试档案" {
		t.Fatalf("profile = %q", app.profile.Peek())
	}
	if len(app.profiles.Peek()) < 2 {
		t.Fatalf("profiles = %v", app.profiles.Peek())
	}
	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	if !tt.HasText("NVR Status") {
		t.Fatal("view did not render after profile create")
	}
	assertCleanReactivity(t, tt)
}

func TestHistoryEmptyState(t *testing.T) {
	app := newTestApp(t)
	app.openHistory()
	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	if !tt.HasText("历史报告") {
		t.Fatalf("missing history dialog; texts=%v", tt.Texts())
	}
	if !tt.HasText("暂无历史报告") {
		t.Fatalf("missing empty history; texts=%v", tt.Texts())
	}
	assertCleanReactivity(t, tt)
}

func TestThemeValuesRender(t *testing.T) {
	for _, mode := range []string{"跟随系统", "浅色", "深色"} {
		app := newTestApp(t)
		app.themeMode.Set(mode)
		tt := ui.NewTester(app.View, 1280, 820)
		if !tt.HasText("NVR Status") {
			tt.Close()
			t.Fatalf("%s: view failed", mode)
		}
		assertCleanReactivity(t, tt)
		tt.Close()
	}
}

func TestSettingsPanelRenders(t *testing.T) {
	app := newTestApp(t)
	app.settingsOpen.Set(true)
	app.modeSeg.Set(1)
	app.avSave.Set(true)
	tt := ui.NewTester(app.View, 1000, 700)
	t.Cleanup(tt.Close)
	if !tt.HasText("扫描设置") {
		t.Fatal("missing settings toggle")
	}
	if !tt.HasText("回溯窗口") {
		t.Fatalf("missing settings form; texts=%v", tt.Texts())
	}
	assertCleanReactivity(t, tt)
}

func TestDeviceFormRenders(t *testing.T) {
	app := newTestApp(t)
	app.beginAddDevice()
	app.draftIP.Set("192.0.2.99")
	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	if !tt.HasText("添加设备") || !tt.HasText("IP 地址") {
		t.Fatalf("device form missing; texts=%v", tt.Texts())
	}
	assertCleanReactivity(t, tt)
}

func TestDetailModalRenders(t *testing.T) {
	app := newTestApp(t)
	yes := true
	rec := model.Record{Channel: "1", Name: "前门", Online: "true", RecordingEnabled: &yes,
		RecordingMode: "连续录像", DiskStatus: model.StatusOK, RecordingOK: model.StatusOK,
		VideoProbe: model.StatusOK, AudioProbe: model.StatusOK, ProbeDetail: "视频正常 / 音频正常",
		Resolution: "1920x1080", VideoCodec: "h264", AudioCodec: "aac"}
	app.report.Set(&model.Report{DeviceName: "NVR-A", Records: []model.Record{rec},
		Health: model.HealthSummary{Status: model.StatusOK, Stats: model.HealthStats{ChannelTotal: 1, Online: 1, CameraTotal: 1, RecordingOK: 1}}})
	app.detailRec.Set(&rec)
	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	if !tt.HasText("通道 1 · 前门") || !tt.HasText("1920x1080") {
		t.Fatalf("detail missing; texts=%v", tt.Texts())
	}
	assertCleanReactivity(t, tt)
}

func TestHistoryListsSavedReport(t *testing.T) {
	app := newTestApp(t)
	yes := true
	rep := model.Report{DeviceName: "NVR-H", IP: "192.0.2.77",
		Health:  model.HealthSummary{Status: model.StatusOK, Stats: model.HealthStats{ChannelTotal: 1, CameraTotal: 1, Online: 1}},
		Records: []model.Record{{Channel: "1", Name: "前门", RecordingEnabled: &yes, RecordingOK: model.StatusOK}}}
	if _, err := history.SaveReport(rep); err != nil {
		t.Fatal(err)
	}
	app.openHistory()
	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	if !tt.HasText("NVR-H") {
		t.Fatalf("history entry missing; texts=%v", tt.Texts())
	}
	if !tt.HasText("历史报告") {
		t.Fatal("history dialog missing")
	}
	assertCleanReactivity(t, tt)
}

func TestClickSettingsToggle(t *testing.T) {
	app := newTestApp(t)
	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	btn := fmt.Sprintf("设置 · %d分 · %d并发", lookbackMinutes(app.lookbackValue.Peek(), app.lookbackUnit.Peek()), int(app.workers.Peek()))
	if err := tt.Click(btn); err != nil {
		t.Fatalf("click: %v", err)
	}
	tt.Frame()
	if !app.settingsOpen.Peek() {
		t.Fatal("settings did not open")
	}
	if !tt.HasText("回溯窗口") {
		t.Fatalf("settings missing; texts=%v", tt.Texts())
	}
	assertCleanReactivity(t, tt)
}

func TestClickAddDevice(t *testing.T) {
	app := newTestApp(t)
	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	if err := tt.Click("添加"); err != nil {
		t.Fatalf("click: %v", err)
	}
	tt.Frame()
	if !app.deviceDialogOpen.Peek() {
		t.Fatal("device form did not open")
	}
	if !tt.HasText("添加设备") {
		t.Fatalf("modal missing; texts=%v", tt.Texts())
	}
	assertCleanReactivity(t, tt)
}

func TestClickStartScan(t *testing.T) {
	srv := fakeNVR(t)
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	app := newTestApp(t)
	app.devices.Set([]model.Device{{Name: "NVR-GUI", IP: u.Hostname(), Port: port, Username: "admin", Password: "pw"}})
	app.target.Set("NVR-GUI")
	app.applyOptions(model.DefaultScanOptions())
	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	if err := tt.Click("开始巡检"); err != nil {
		t.Fatalf("click: %v", err)
	}
	done := app.ScanDone()
	if done == nil {
		t.Fatal("scan did not start")
	}
	pumpUntil(t, tt, 10*time.Second, func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	})
	rep := app.report.Peek()
	if rep == nil || rep.Error != "" {
		t.Fatalf("scan failed: %+v logs=%v", rep, app.logs.Peek())
	}
	assertCleanReactivity(t, tt)
}

func TestClickDeviceRowSelectsTarget(t *testing.T) {
	app := newTestApp(t)
	devs := append(app.devices.Peek(), model.Device{Name: "NVR2", IP: "192.0.2.2", Port: 80, Username: "admin"})
	app.devices.Set(devs)
	app.rebuildTargets()
	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	chooseTarget(t, app, tt, "NVR2  ·  192.0.2.2")
	if app.target.Peek() != "NVR2" || app.selectedDev.Peek() != 1 {
		t.Fatalf("target=%q selectedDev=%d", app.target.Peek(), app.selectedDev.Peek())
	}
	tt.Frame()
	if err := tt.Click("管理设备"); err != nil {
		t.Fatalf("manage click: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("编辑当前设备…"); err != nil {
		t.Fatalf("edit menu: %v", err)
	}
	tt.Frame()
	if !app.deviceDialogOpen.Peek() {
		t.Fatal("edit form did not open")
	}
	assertCleanReactivity(t, tt)
}

func TestDiffSectionRenders(t *testing.T) {
	app := newTestApp(t)
	app.seedDemoReport()
	app.diff.Set(&history.Diff{HealthBefore: "良好", HealthAfter: "警告",
		NewIssues: []string{"通道 3 仓库: 录像 异常"}})
	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	if !tt.HasText("与上次相比") || !tt.HasText("新增异常 1") {
		t.Fatalf("diff missing; texts=%v", tt.Texts())
	}
	assertCleanReactivity(t, tt)
}

func TestClickTableRowSelects(t *testing.T) {
	app := newTestApp(t)
	app.seedDemoReport()
	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	if err := tt.Click("前门"); err != nil {
		t.Fatalf("click: %v", err)
	}
	tt.Frame()
	if got := app.selectedRecKey.Peek(); got != "|1" {
		t.Fatalf("selectedRecKey = %q, want |1", got)
	}
	assertCleanReactivity(t, tt)
}

func TestClickHistoryRowSelects(t *testing.T) {
	app := newTestApp(t)
	rep := model.Report{DeviceName: "NVR-H2", IP: "192.0.2.78",
		Health:  model.HealthSummary{Status: model.StatusOK, Stats: model.HealthStats{ChannelTotal: 1}},
		Records: []model.Record{{Channel: "1", Name: "前门"}}}
	savedPath, err := history.SaveReport(rep)
	if err != nil {
		t.Fatal(err)
	}
	app.openHistory()
	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	if err := tt.Click("NVR-H2"); err != nil {
		t.Fatalf("click: %v", err)
	}
	tt.Frame()
	if app.historySelPath.Peek() != savedPath {
		t.Fatalf("historySelPath = %q, want %q", app.historySelPath.Peek(), savedPath)
	}
	assertCleanReactivity(t, tt)
}

func TestClickAllDevicesRow(t *testing.T) {
	app := newTestApp(t)
	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	chooseTarget(t, app, tt, "全部设备（1 台）")
	if app.target.Peek() != allDevices || app.selectedDev.Peek() != -1 {
		t.Fatalf("target=%q selectedDev=%d", app.target.Peek(), app.selectedDev.Peek())
	}
	assertCleanReactivity(t, tt)
}

func TestSelectDeviceAfterAllMode(t *testing.T) {
	app := newTestApp(t)
	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	chooseTarget(t, app, tt, "全部设备（1 台）")
	if app.target.Peek() != allDevices {
		t.Fatalf("target after all = %q", app.target.Peek())
	}
	chooseTarget(t, app, tt, "NVR1  ·  192.168.1.100")
	if app.target.Peek() != "NVR1" || app.selectedDev.Peek() != 0 {
		t.Fatalf("target=%q selectedDev=%d", app.target.Peek(), app.selectedDev.Peek())
	}
	assertCleanReactivity(t, tt)
}

func TestDeviceTargetSticksAcrossFrames(t *testing.T) {
	app := newTestApp(t)
	devs := append(app.devices.Peek(), model.Device{Name: "NVR2", IP: "192.0.2.2", Port: 80, Username: "admin"})
	app.devices.Set(devs)
	app.rebuildTargets()
	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	chooseTarget(t, app, tt, "NVR2  ·  192.0.2.2")
	for i := 0; i < 3; i++ {
		tt.Frame()
	}
	if app.target.Peek() != "NVR2" || app.selectedDev.Peek() != 1 {
		t.Fatalf("target=%q selectedDev=%d", app.target.Peek(), app.selectedDev.Peek())
	}
	assertCleanReactivity(t, tt)
}

func TestQuickDeepToggle(t *testing.T) {
	app := newTestApp(t)
	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	if err := tt.Click("深度巡检"); err != nil {
		t.Fatalf("click deep: %v", err)
	}
	tt.Frame()
	if !app.options().DeepAVCheck {
		t.Fatal("deep check did not turn on")
	}
	tt.Frame()
	if err := tt.Click("快速巡检"); err != nil {
		t.Fatalf("click quick: %v", err)
	}
	tt.Frame()
	if app.options().DeepAVCheck {
		t.Fatal("deep check did not turn off")
	}
	assertCleanReactivity(t, tt)
}

func TestScanDiffUsesPreviousArchive(t *testing.T) {
	srv := fakeNVR(t)
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	ip := u.Hostname()

	app := newTestApp(t)
	if _, err := history.SaveReport(model.Report{
		DeviceName: "NVR-GUI",
		IP:         ip,
		Health:     model.HealthSummary{Status: "严重"},
	}); err != nil {
		t.Fatal(err)
	}

	app.devices.Set([]model.Device{{Name: "NVR-GUI", IP: ip, Port: port, Username: "admin", Password: "pw"}})
	app.target.Set("NVR-GUI")
	app.applyOptions(model.DefaultScanOptions())

	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	if err := tt.Click("开始巡检"); err != nil {
		t.Fatalf("click: %v", err)
	}
	done := app.ScanDone()
	if done == nil {
		t.Fatal("scan did not start")
	}
	pumpUntil(t, tt, 10*time.Second, func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	})
	pumpUntil(t, tt, 5*time.Second, func() bool {
		return app.DiffFor(ip) != nil
	})
	d := app.DiffFor(ip)
	if d.HealthBefore != "严重" {
		t.Fatalf("对比基准应为归档的上一份（严重），实际 HealthBefore=%q", d.HealthBefore)
	}
	if d.HealthAfter == "" {
		t.Fatal("HealthAfter 为空")
	}
	assertCleanReactivity(t, tt)
}

func TestFinishScanArchivesEverySuccessfulDevice(t *testing.T) {
	app := newTestApp(t)
	reps := []model.Report{
		{DeviceName: "NVR-1", IP: "10.0.0.1", Health: model.HealthSummary{Status: "良好"}},
		{DeviceName: "NVR-2", IP: "10.0.0.2", Error: "连接超时"},
		{DeviceName: "NVR-3", IP: "10.0.0.3", Health: model.HealthSummary{Status: "警告"}},
	}
	app.reports.Set(reps)
	app.finishScan(&reps[len(reps)-1])

	if app.report.Peek().IP != "10.0.0.3" {
		t.Fatalf("app.report IP = %q, want 10.0.0.3", app.report.Peek().IP)
	}
	entries, err := history.ListReports()
	if err != nil {
		t.Fatalf("ListReports: %v", err)
	}
	ips := map[string]bool{}
	for _, e := range entries {
		ips[e.IP] = true
	}
	if !ips["10.0.0.1"] || !ips["10.0.0.3"] {
		t.Fatalf("expected both NVR-1 and NVR-3 archived, got %#v", ips)
	}
	if ips["10.0.0.2"] {
		t.Fatalf("failed device NVR-2 should not be archived: %#v", ips)
	}
}

func TestScanCompletesWithAsyncPost(t *testing.T) {
	srv := fakeNVR(t)
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())

	app := newTestApp(t)
	queue := make(chan func(), 64)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case fn := <-queue:
				time.Sleep(15 * time.Millisecond)
				app.stateMu.Lock()
				fn()
				app.stateMu.Unlock()
			case <-stop:
				return
			}
		}
	}()
	app.postFn = func(fn func()) { queue <- fn }

	app.devices.Set([]model.Device{{Name: "NVR-Async", IP: u.Hostname(), Port: port, Username: "admin", Password: "pw"}})
	app.target.Set("NVR-Async")
	app.applyOptions(model.DefaultScanOptions())

	app.startScan()
	done := app.ScanDone()
	if done == nil {
		t.Fatal("scan did not start")
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("scan timed out")
	}

	app.stateMu.Lock()
	defer app.stateMu.Unlock()
	if app.progressLabel.Peek() == "巡检已取消" {
		t.Fatalf("finished scan misclassified as cancelled; logs=%v", app.logs.Peek())
	}
	rep := app.report.Peek()
	if rep == nil || rep.Error != "" {
		t.Fatalf("expected valid report, got %+v; logs=%v", rep, app.logs.Peek())
	}
}

func TestTargetDevicesReturnsCopyAndRenamePreservesSelection(t *testing.T) {
	app := newTestApp(t)
	app.devices.Set([]model.Device{
		{Name: "NVR-1", IP: "192.0.2.1", Port: 80, Username: "admin"},
		{Name: "NVR-2", IP: "192.0.2.2", Port: 80, Username: "admin"},
	})
	app.target.Set(allDevices)
	devs := app.targetDevices()
	devs[0].Name = "MUTATED"
	if app.devices.Peek()[0].Name != "NVR-1" {
		t.Fatalf("targetDevices aliased app.devices: got %q", app.devices.Peek()[0].Name)
	}

	app.editingDevice = 1
	app.selectedDev.Set(1)
	app.target.Set("NVR-2")
	app.draftName.Set("NVR-2-Renamed")
	app.draftIP.Set("192.0.2.2")
	app.draftPort.Set("80")
	app.draftUser.Set("admin")
	app.commitDeviceForm()
	if app.deviceErr.Peek() != "" {
		t.Fatalf("unexpected deviceErr: %q", app.deviceErr.Peek())
	}
	if app.selectedDev.Peek() != 1 || app.target.Peek() != "NVR-2-Renamed" {
		t.Fatalf("after rename: selectedDev=%d target=%q", app.selectedDev.Peek(), app.target.Peek())
	}

	app.editingDevice = -1
	app.draftName.Set("NVR-1")
	app.draftIP.Set("192.0.2.3")
	app.draftPort.Set("80")
	app.draftUser.Set("admin")
	app.commitDeviceForm()
	if app.deviceErr.Peek() == "" {
		t.Fatal("duplicate device name should set deviceErr")
	}
	if len(app.devices.Peek()) != 2 {
		t.Fatalf("duplicate device should not be added: len=%d", len(app.devices.Peek()))
	}
}

func TestScanDoneRemainsNonNilAfterFastFinish(t *testing.T) {
	app := newTestApp(t)
	app.scanDone = make(chan struct{})
	app.finishScan(&model.Report{DeviceName: "NVR-Fast", IP: "192.0.2.9"})
	done := app.ScanDone()
	if done == nil {
		t.Fatal("ScanDone() returned nil after finishScan")
	}
	select {
	case <-done:
	default:
		t.Fatal("ScanDone() channel should already be closed")
	}
}

func TestAlarmsAndSysStatusRender(t *testing.T) {
	app := newTestApp(t)
	app.report.Set(&model.Report{
		DeviceName: "NVR-Alarm",
		IP:         "192.0.2.10",
		Info:       map[string]string{"型号": "DS-8864", "固件版本": "V4.84"},
		SysStatus:  map[string]string{"运行时长": "2天3小时", "内存使用率": "54.3%"},
		Health: model.HealthSummary{
			Status:   model.StatusWarn,
			Warnings: []string{"1块硬盘处于休眠状态"},
		},
		Alarms: []model.Alarm{
			{Type: "硬盘异常", Disk: "hdd2", Description: "磁盘掉线"},
		},
	})
	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	if !tt.HasText("活动报警 1 条 · 预警 1 条") {
		t.Fatalf("missing alarm summary header; texts=%v", tt.Texts())
	}
	if !tt.HasText("[报警] 硬盘异常 · hdd2 · 磁盘掉线") {
		t.Fatalf("missing alarm detail text; texts=%v", tt.Texts())
	}
	if !tt.HasText("运行 2天3小时") || !tt.HasText("内存 54.3%") {
		t.Fatalf("missing SysStatus in header; texts=%v", tt.Texts())
	}
	assertCleanReactivity(t, tt)
}

func TestPickInitialReportIndex(t *testing.T) {
	reps := []model.Report{
		{DeviceName: "OK", Health: model.HealthSummary{Status: "良好"}},
		{DeviceName: "Warn", Health: model.HealthSummary{Status: model.StatusWarn}},
		{DeviceName: "Fail", Error: "timeout"},
	}
	if got := pickInitialReportIndex(reps); got != 2 {
		t.Fatalf("pickInitialReportIndex = %d, want 2 (Error)", got)
	}
	reps[2] = model.Report{DeviceName: "OK2", Health: model.HealthSummary{Status: "良好"}}
	if got := pickInitialReportIndex(reps); got != 1 {
		t.Fatalf("pickInitialReportIndex = %d, want 1 (Warn)", got)
	}
	reps[1].Health.Status = "良好"
	if got := pickInitialReportIndex(reps); got != 0 {
		t.Fatalf("pickInitialReportIndex = %d, want 0", got)
	}
}

func TestVisibleRecordsDescendingSortStrictWeakOrder(t *testing.T) {
	app := newTestApp(t)
	app.report.Set(&model.Report{
		DeviceName: "NVR-Sort",
		Records: []model.Record{
			{Channel: "cam-a", Name: "相同名称", RecordingOK: model.StatusOK},
			{Channel: "cam-b", Name: "相同名称", RecordingOK: model.StatusBad},
			{Channel: "cam-c", Name: "不同名称", RecordingOK: model.StatusOK},
		},
	})
	for _, col := range []string{"channel", "name", "recording"} {
		app.tableSort.Set(ui.SortOrder{Column: col, Descending: true})
		got1 := app.visibleRecords()
		got2 := app.visibleRecords()
		if len(got1) != 3 || len(got2) != 3 {
			t.Fatalf("col=%s len=%d", col, len(got1))
		}
		for i := range got1 {
			if got1[i].Channel != got2[i].Channel {
				t.Fatalf("col=%s unstable descending sort: %v vs %v", col, got1, got2)
			}
		}
		if col == "recording" && got1[0].RecordingOK != model.StatusOK {
			t.Fatalf("recording descending should put OK last->first, got %q first", got1[0].RecordingOK)
		}
	}
}

func TestDeviceFormAcceptsHostname(t *testing.T) {
	app := newTestApp(t)
	app.editingDevice = -1
	app.draftName.Set("NVR-DDNS")
	app.draftIP.Set("nvr-office.local")
	app.draftPort.Set("80")
	app.draftUser.Set("admin")
	app.commitDeviceForm()
	if app.deviceErr.Peek() != "" {
		t.Fatalf("valid hostname rejected: %q", app.deviceErr.Peek())
	}
	devs := app.devices.Peek()
	if len(devs) == 0 || devs[len(devs)-1].IP != "nvr-office.local" {
		t.Fatalf("hostname device not saved: %+v", devs)
	}

	app.editingDevice = -1
	app.draftName.Set("NVR-Bad")
	app.draftIP.Set("bad host/1")
	app.commitDeviceForm()
	if app.deviceErr.Peek() == "" {
		t.Fatal("invalid hostname should set deviceErr")
	}
}

func TestSettingsHintWhileScanning(t *testing.T) {
	app := newTestApp(t)
	tt := ui.NewTester(app.View, 1280, 820)
	t.Cleanup(tt.Close)
	if tt.HasText("修改在下一次巡检生效") {
		t.Fatal("hint should not show when idle")
	}
	app.scanning.Set(true)
	tt.Frame()
	if !tt.HasText("修改在下一次巡检生效") {
		t.Fatalf("sidebar should show next-scan hint while scanning; texts=%v", tt.Texts())
	}
	app.settingsOpen.Set(true)
	tt.Frame()
	if !tt.HasText("巡检进行中，修改在下一次巡检生效") {
		t.Fatalf("settings dialog should show next-scan hint while scanning; texts=%v", tt.Texts())
	}
	assertCleanReactivity(t, tt)
}
