package nvgui

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nvrstatus/internal/config"
	"nvrstatus/internal/health"
	"nvrstatus/internal/history"
	"nvrstatus/internal/model"
	"nvrstatus/internal/scan"
	"nvrstatus/internal/util"
)

// logLine is one line of the scan log.
type logLine struct {
	ID    int
	Text  string
	Level string // info | step | ok | warn | error
}

type profileDialogKind int

const (
	profileDialogNone profileDialogKind = iota
	profileDialogNew
	profileDialogSaveAs
	profileDialogRename
)

type confirmKind int

const (
	confirmNone confirmKind = iota
	confirmDeleteDevice
	confirmDeleteProfile
)

// Settings is the small UI state persisted beside profiles.json.
type Settings struct {
	Theme        string             `json:"theme"` // 跟随系统 | 浅色 | 深色
	SideWidth    float32            `json:"side_width"`
	ColumnsOrder []string           `json:"columns_order,omitempty"`
	ColumnsWidth map[string]float32 `json:"columns_widths,omitempty"`
	LastTarget   string             `json:"last_target,omitempty"`
}

// App is the retained, signal-driven window state.
type App struct {
	win     *mygo.Window
	postFn  func(func()) // optional test hook to simulate async UI dispatch
	ctxMu   sync.Mutex
	uiCtx   *ui.Context
	postMu  sync.Mutex // serializes headless fallback posts without holding stateMu
	stateMu sync.Mutex // kept for external/UI-thread serialization (e.g. DiffFor)
	scanMu  sync.Mutex // guards win, cancelScan, scanDone, scanSeq
	runner  *scan.Runner
	store   *config.Store

	startupErr     *ui.Signal[string]
	settingsMu     sync.Mutex
	settings       Settings
	settingsCancel func()
	profileDefault int

	ffmpegOnce sync.Once
	ffmpegOK   bool

	// profiles
	profiles *ui.Signal[[]string]
	profile  *ui.Signal[string]

	// devices
	devices          *ui.Signal[[]model.Device]
	target           *ui.Signal[string]
	selectedDev      *ui.Signal[int]
	deviceDialogOpen *ui.Signal[bool]
	editingDevice    int
	draftName        *ui.Signal[string]
	draftIP          *ui.Signal[string]
	draftPort        *ui.Signal[string]
	draftUser        *ui.Signal[string]
	draftPass        *ui.Signal[string]
	draftSSL         *ui.Signal[bool]
	deviceErr        *ui.Signal[string]

	// scan form
	lookbackValue *ui.Signal[float64]
	lookbackUnit  *ui.Signal[string]
	workers       *ui.Signal[float64]
	deviceWorkers *ui.Signal[float64]
	noSearch      *ui.Signal[bool]
	modeSeg       *ui.Signal[int] // 0 = 快速巡检, 1 = 深度巡检
	avSeconds     *ui.Signal[float64]
	avWorkers     *ui.Signal[float64]
	avLimit       *ui.Signal[float64]
	silenceDB     *ui.Signal[float64]
	busyStart     *ui.Signal[float64]
	busyEnd       *ui.Signal[float64]
	busyDaysAgo   *ui.Signal[float64]
	avSave        *ui.Signal[bool]
	saveRoot      *ui.Signal[string]
	settingsOpen  *ui.Signal[bool]

	// scanning
	scanning      *ui.Signal[bool]
	singleCheck   *ui.Signal[bool]
	cancelScan    context.CancelFunc
	progress      *ui.Signal[float64]
	progressLabel *ui.Signal[string]
	scanDone      chan struct{}
	// scanSeq increments per scan/profile reset so a late callback from an
	// older run cannot overwrite the current one.
	scanSeq       int
	logs          *ui.Signal[[]logLine]
	nextLogID     int
	logBuf        []logLine
	logFlushTimer *time.Timer
	logExpanded   *ui.Signal[bool]
	logMu         sync.Mutex
	logList       *ui.ListElement[logLine, int]

	// results
	reports        *ui.Signal[[]model.Report]
	report         *ui.Signal[*model.Report]
	resultDevice   *ui.Signal[string]
	diffs          *ui.Signal[map[string]*history.Diff]
	diff           *ui.Signal[*history.Diff]
	selectedRecKey *ui.Signal[string]
	tableSort      *ui.Signal[ui.SortOrder]
	tableLayout    *ui.Signal[ui.TableLayout]
	onlyProblem    *ui.Signal[bool]
	channelFilter  *ui.Signal[string]
	detailRec      *ui.Signal[*model.Record]
	warnExpanded   *ui.Signal[bool]

	// history
	lastHealth     *ui.Signal[map[string]string]
	historyOpen    *ui.Signal[bool]
	historyList    *ui.Signal[[]history.ReportMeta]
	historySelPath *ui.Signal[string]

	// profile dialog / confirmation
	profileDialog  *ui.Signal[profileDialogKind]
	profileDraft   *ui.Signal[string]
	profileErr     *ui.Signal[string]
	confirm        *ui.Signal[confirmKind]
	confirmOpen    *ui.Signal[bool]
	confirmTitle   *ui.Signal[string]
	confirmText    *ui.Signal[string]
	pendingDevice  int
	pendingProfile string
	themeMode      *ui.Signal[string]
	sideWidth      *ui.Signal[float32]

	lastProgressNanos atomic.Int64
}

// New loads profiles and settings and returns the app state.
func New() *App {
	def := model.DefaultScanOptions()
	a := &App{
		startupErr:       ui.NewSignal(""),
		profiles:         ui.NewSignalFunc([]string(nil), nil),
		profile:          ui.NewSignal(""),
		devices:          ui.NewSignalFunc([]model.Device(nil), nil),
		target:           ui.NewSignal(allDevices),
		selectedDev:      ui.NewSignal(-1),
		deviceDialogOpen: ui.NewSignal(false),
		editingDevice:    -1,
		draftName:        ui.NewSignal(""),
		draftIP:          ui.NewSignal(""),
		draftPort:        ui.NewSignal("80"),
		draftUser:        ui.NewSignal("admin"),
		draftPass:        ui.NewSignal(""),
		draftSSL:         ui.NewSignal(false),
		deviceErr:        ui.NewSignal(""),

		lookbackValue: ui.NewSignal(float64(def.Lookback)),
		lookbackUnit:  ui.NewSignal("分钟"),
		workers:       ui.NewSignal(float64(def.Workers)),
		deviceWorkers: ui.NewSignal(float64(max(def.DeviceWorkers, 2))),
		noSearch:      ui.NewSignal(def.NoSearch),
		modeSeg:       ui.NewSignal(0),
		avSeconds:     ui.NewSignal(float64(def.AVSeconds)),
		avWorkers:     ui.NewSignal(float64(def.AVWorkers)),
		avLimit:       ui.NewSignal(float64(def.AVLimit)),
		silenceDB:     ui.NewSignal(def.SilenceDB),
		busyStart:     ui.NewSignal(float64(def.BusyStart)),
		busyEnd:       ui.NewSignal(float64(def.BusyEnd)),
		busyDaysAgo:   ui.NewSignal(float64(def.BusyDaysAgo)),
		avSave:        ui.NewSignal(def.AVSave),
		saveRoot:      ui.NewSignal(def.AVSaveRoot),
		settingsOpen:  ui.NewSignal(false),

		scanning:      ui.NewSignal(false),
		singleCheck:   ui.NewSignal(false),
		progress:      ui.NewSignal(0.0),
		progressLabel: ui.NewSignal(""),
		logs:          ui.NewSignalFunc([]logLine(nil), nil),
		logExpanded:   ui.NewSignal(true),

		reports:        ui.NewSignalFunc([]model.Report(nil), nil),
		report:         ui.NewSignalFunc[*model.Report](nil, nil),
		resultDevice:   ui.NewSignal(""),
		diffs:          ui.NewSignalFunc(map[string]*history.Diff{}, nil),
		diff:           ui.NewSignalFunc[*history.Diff](nil, nil),
		selectedRecKey: ui.NewSignal(""),
		tableSort:      ui.NewSignal(ui.SortOrder{}),
		tableLayout:    ui.NewSignalFunc(ui.TableLayout{}, ui.TableLayout.Equal),
		onlyProblem:    ui.NewSignal(false),
		channelFilter:  ui.NewSignal(""),
		detailRec:      ui.NewSignalFunc[*model.Record](nil, nil),
		warnExpanded:   ui.NewSignal(false),

		lastHealth:     ui.NewSignalFunc(map[string]string{}, nil),
		historyOpen:    ui.NewSignal(false),
		historyList:    ui.NewSignalFunc([]history.ReportMeta(nil), nil),
		historySelPath: ui.NewSignal(""),

		profileDialog: ui.NewSignal(profileDialogNone),
		profileDraft:  ui.NewSignal(""),
		profileErr:    ui.NewSignal(""),
		confirm:       ui.NewSignal(confirmNone),
		confirmOpen:   ui.NewSignal(false),
		confirmTitle:  ui.NewSignal("请确认"),
		confirmText:   ui.NewSignal(""),
		pendingDevice: -1,
		themeMode:     ui.NewSignal("跟随系统"),
		sideWidth:     ui.NewSignal[float32](340),
	}
	a.loadSettings()
	a.store = config.New("")
	if err := a.store.LoadErr(); err != nil {
		a.startupErr.Set("读取配置失败: " + err.Error())
	}
	a.reloadProfiles()
	name := ""
	if a.store != nil {
		name = a.store.ActiveName()
	}
	a.applyProfile(name)
	a.runner = scan.NewRunner(scan.Options{
		DefaultSaveRoot: filepath.Join(config.AppDataDir(), "av_samples"),
		Logger:          func(msg string) { a.logFromWorker(msg, "warn") },
	})
	return a
}

// SetWindow is called by main once the window exists.
func (a *App) SetWindow(w *mygo.Window) {
	a.scanMu.Lock()
	a.win = w
	a.scanMu.Unlock()
}

func (a *App) getWindow() *mygo.Window {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	return a.win
}

func (a *App) currentScanSeq() int {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	return a.scanSeq
}

func (a *App) nextScanSeq() int {
	a.scanMu.Lock()
	a.scanSeq++
	seq := a.scanSeq
	a.scanMu.Unlock()
	return seq
}

func (a *App) isCurrentSeq(seq int) bool {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	return a.scanSeq == seq
}

func (a *App) clearCancelScanIfSeq(seq int) {
	a.scanMu.Lock()
	if a.scanSeq == seq {
		a.cancelScan = nil
	}
	a.scanMu.Unlock()
}

func (a *App) setUIContext(c *ui.Context) {
	a.ctxMu.Lock()
	a.uiCtx = c
	a.ctxMu.Unlock()
}

func (a *App) clearUIContext(c *ui.Context) {
	a.ctxMu.Lock()
	if a.uiCtx == c {
		a.uiCtx = nil
	}
	a.ctxMu.Unlock()
}

func (a *App) getUIContext() *ui.Context {
	a.ctxMu.Lock()
	defer a.ctxMu.Unlock()
	return a.uiCtx
}

const allDevices = "全部设备"

// View mounts the retained 1.0 UI once when the window or tester opens.
func (a *App) View() {
	c := ui.Current()
	a.setUIContext(c)
	ui.OnCleanup(func() { a.clearUIContext(c) })

	ui.Shortcut(ui.Cmd, ui.KeyR, func() {
		if !a.scanning.Peek() && !a.singleCheck.Peek() {
			a.startScan()
		}
	})

	ui.Effect(func() {
		switch a.themeMode.Get() {
		case "浅色":
			c.SetTheme(ui.LightTheme())
		case "深色":
			c.SetTheme(ui.DarkTheme())
		default:
			c.SetTheme(nil)
		}
	})

	settingsFirstRun := true
	ui.Effect(func() {
		_ = a.themeMode.Get()
		_ = a.tableLayout.Get()
		_ = a.sideWidth.Get()
		if settingsFirstRun {
			settingsFirstRun = false
			return
		}
		a.scheduleSaveSettings(c)
	})
	ui.OnCleanup(func() { a.cancelSettingsTimer() })

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background)).Children(func() {
		ui.Show(func() bool { return a.startupErr.Get() != "" }, func() {
			ui.Row().Style(
				s.Padding(10, 14),
				s.Align(s.Center),
				s.Background(s.Palette.Warning.Alpha(0.16)),
			).Children(func() {
				ui.Text(a.startupErr).Style(s.FontSize(12), s.Grow(1))
				ui.Button("知道了").OnClick(func() { a.startupErr.Set("") })
			})
		})
		ui.Split(a.sideWidth, a.sidebar, a.content).
			Limits(ui.SplitLimits{FirstMin: 240, FirstMax: 480}).
			Reset(340).
			Style(s.Grow(1), s.Width(s.Fill), s.Height(s.Fill))
	})

	a.dialogs()
}

// options converts the form signal values into scan options.
func (a *App) options() model.ScanOptions {
	o := model.DefaultScanOptions()
	o.Lookback = lookbackMinutes(a.lookbackValue.Peek(), a.lookbackUnit.Peek())
	o.LookbackUnit = unitKey(a.lookbackUnit.Peek())
	o.Workers = int(a.workers.Peek())
	o.DeviceWorkers = int(a.deviceWorkers.Peek())
	o.NoSearch = a.noSearch.Peek()
	o.DeepAVCheck = a.modeSeg.Peek() == 1
	o.AVSeconds = int(a.avSeconds.Peek())
	o.AVWorkers = int(a.avWorkers.Peek())
	o.AVLimit = int(a.avLimit.Peek())
	o.SilenceDB = a.silenceDB.Peek()
	o.BusyStart = int(a.busyStart.Peek())
	o.BusyEnd = int(a.busyEnd.Peek())
	o.BusyDaysAgo = int(a.busyDaysAgo.Peek())
	o.AVSave = o.DeepAVCheck && a.avSave.Peek()
	o.AVSaveRoot = strings.TrimSpace(a.saveRoot.Peek())
	return o
}

func (a *App) applyOptions(o model.ScanOptions) {
	// Saving clips is a deep-AV feature: scan.Build treats AVSave as an
	// implicit deep switch. Normalize the persisted state so the dialog and
	// the actual scan cannot disagree when an older profile has AVSave=true
	// but DeepAVCheck=false.
	if o.AVSave {
		o.DeepAVCheck = true
	}
	unit := "分钟"
	value := float64(o.Lookback)
	if o.LookbackUnit == "hour" && o.Lookback%60 == 0 {
		unit = "小时"
		value = float64(o.Lookback / 60)
	} else if o.LookbackUnit == "day" && o.Lookback%(24*60) == 0 {
		unit = "天"
		value = float64(o.Lookback / (24 * 60))
	}
	a.lookbackUnit.Set(unit)
	a.lookbackValue.Set(value)
	a.workers.Set(float64(o.Workers))
	dw := o.DeviceWorkers
	if dw <= 0 {
		dw = 2
	}
	a.deviceWorkers.Set(float64(dw))
	a.noSearch.Set(o.NoSearch)
	if o.DeepAVCheck {
		a.modeSeg.Set(1)
	} else {
		a.modeSeg.Set(0)
	}
	a.avSeconds.Set(float64(o.AVSeconds))
	a.avWorkers.Set(float64(o.AVWorkers))
	a.avLimit.Set(float64(o.AVLimit))
	a.silenceDB.Set(o.SilenceDB)
	a.busyStart.Set(float64(o.BusyStart))
	a.busyEnd.Set(float64(o.BusyEnd))
	a.busyDaysAgo.Set(float64(o.BusyDaysAgo))
	a.avSave.Set(o.AVSave)
	a.saveRoot.Set(o.AVSaveRoot)
}

func (a *App) reloadProfiles() {
	if a.store == nil {
		return
	}
	names := a.store.ListProfiles()
	sort.Strings(names)
	a.profiles.Set(names)
}

// applyProfile loads a profile into the form state.
func (a *App) applyProfile(name string) {
	if a.store == nil {
		return
	}
	if name == "" {
		name = a.store.ActiveName()
	}
	prof, err := a.store.GetProfile(name)
	if err != nil {
		a.startupErr.Set("读取档案失败: " + err.Error())
		return
	}
	// ResolveDevices fills passwords from the OS credential store.
	devices, err := a.store.ResolveDevices(name)
	if err != nil {
		a.startupErr.Set("读取设备凭证失败: " + err.Error())
		return
	}
	a.profile.Set(name)
	a.profileDefault = prof.Default
	a.devices.Set(slices.Clone(devices))

	opts := prof.ScanOptions
	if opts.Lookback <= 0 {
		opts.Lookback = 60
	}
	a.applyOptions(opts)
	a.rebuildTargets()

	a.settingsMu.Lock()
	lastTarget := a.settings.LastTarget
	a.settingsMu.Unlock()

	selIdx := -1
	targetName := allDevices
	if len(devices) > 0 {
		selIdx = 0
		targetName = deviceName(devices[0], 0)
		if lastTarget == allDevices {
			selIdx = -1
			targetName = allDevices
		} else if lastTarget != "" {
			for i, d := range devices {
				if deviceName(d, i) == lastTarget {
					selIdx = i
					targetName = lastTarget
					break
				}
			}
		}
	}
	a.selectedDev.Set(selIdx)
	a.target.Set(targetName)

	// Cancel any active scan before advancing scanSeq and clearing state so
	// late callbacks cannot land on the newly selected profile.
	a.cancelRunning()
	a.scanMu.Lock()
	a.scanSeq++
	a.cancelScan = nil
	a.scanMu.Unlock()
	a.scanning.Set(false)
	a.singleCheck.Set(false)
	a.closeScanDone()
	a.warnExpanded.Set(false)
	a.report.Set(nil)
	a.reports.Set(nil)
	a.diff.Set(nil)
	a.diffs.Set(map[string]*history.Diff{})
	a.selectedRecKey.Set("")
	a.store.SetActive(name)
	a.saveSettings()
}

// rebuildTargets refreshes the scan-target choices after device edits.
func (a *App) rebuildTargets() {
	devs := a.devices.Peek()
	cur := a.target.Peek()
	if cur == allDevices {
		return
	}
	for i, d := range devs {
		if deviceName(d, i) == cur {
			return
		}
	}
	a.target.Set(allDevices)
	a.selectedDev.Set(-1)
}

func (a *App) targetDevices() []model.Device {
	devs := a.devices.Peek()
	curTarget := a.target.Peek()
	if curTarget == "" || curTarget == allDevices {
		return slices.Clone(devs)
	}
	idx := a.selectedDev.Peek()
	if idx >= 0 && idx < len(devs) && deviceName(devs[idx], idx) == curTarget {
		return []model.Device{devs[idx]}
	}
	for i, d := range devs {
		if deviceName(d, i) == curTarget {
			return []model.Device{d}
		}
	}
	return nil
}

// saveProfile persists the current devices and options into profiles.json.
func (a *App) saveProfile() {
	name := a.profile.Peek()
	if a.store == nil || name == "" {
		return
	}
	prof := &model.Profile{
		Name:        name,
		Devices:     slices.Clone(a.devices.Peek()),
		Default:     a.profileDefault,
		ScanOptions: a.options(),
	}
	if err := a.store.UpdateProfile(name, prof); err != nil {
		a.logf("保存档案失败: "+err.Error(), "error")
	}
}

// startScan launches an inspection in the background.
func (a *App) startScan() {
	if a.scanning.Peek() || a.store == nil {
		return
	}
	a.saveProfile()
	devices := a.targetDevices()
	if len(devices) == 0 {
		a.logf("没有可巡检的设备，请先添加设备", "error")
		return
	}
	opts := a.options()
	ctx, cancel := context.WithCancel(context.Background())
	a.scanMu.Lock()
	a.cancelScan = cancel
	a.scanSeq++
	seq := a.scanSeq
	a.scanDone = make(chan struct{})
	a.scanMu.Unlock()
	a.scanning.Set(true)
	a.singleCheck.Set(false)
	a.warnExpanded.Set(false)
	a.progress.Set(0)
	a.progressLabel.Set("准备巡检…")
	a.reports.Set(nil)
	a.logf(fmt.Sprintf("开始巡检：%s（%d 台设备）", a.target.Peek(), len(devices)), "step")

	go func() {
		defer cancel()
		defer func() {
			if r := recover(); r != nil {
				a.post(func() {
					if !a.isCurrentSeq(seq) {
						return
					}
					a.flushLogsSync()
					a.scanning.Set(false)
					a.singleCheck.Set(false)
					a.clearCancelScanIfSeq(seq)
					a.logf(fmt.Sprintf("巡检异常终止: %v", r), "error")
					a.closeScanDoneIfSeq(seq)
				})
			}
		}()
		progress := func(p model.Progress) {
			now := time.Now().UnixNano()
			if p.Message != "" {
				a.logFromWorker(p.Message, progressLevel(p.Phase))
			}
			shouldPost := p.Overall >= 1
			if !shouldPost {
				for {
					prev := a.lastProgressNanos.Load()
					if now-prev <= int64(80*time.Millisecond) {
						break
					}
					if a.lastProgressNanos.CompareAndSwap(prev, now) {
						shouldPost = true
						break
					}
				}
			} else {
				a.lastProgressNanos.Store(now)
			}
			if shouldPost {
				a.post(func() {
					if !a.isCurrentSeq(seq) {
						return
					}
					a.progress.Set(p.Overall)
					if p.Message != "" {
						a.progressLabel.Set(p.Message)
					}
				})
			}
		}
		onNVR := func(n *scan.NVR) {
			n.SetContext(ctx)
		}
		if len(devices) == 1 {
			rep := a.runner.RunWith(devices[0], opts, deviceName(devices[0], 0), progress, onNVR)
			cancelled := ctx.Err() != nil
			a.post(func() {
				if !a.isCurrentSeq(seq) {
					return
				}
				if cancelled {
					a.finishScanCancelled()
					return
				}
				reps := []model.Report{rep}
				a.reports.Set(reps)
				a.finishScan(&reps[0])
			})
			return
		}
		onDevice := func(rep model.Report) {
			a.post(func() {
				if !a.isCurrentSeq(seq) {
					return
				}
				cur := maps.Clone(a.lastHealth.Peek())
				if cur == nil {
					cur = map[string]string{}
				}
				if rep.Error != "" {
					cur[rep.IP] = "失败"
				} else if rep.Health.Status != "" {
					cur[rep.IP] = rep.Health.Status
				}
				a.lastHealth.Set(cur)
			})
		}
		reps := a.runner.QueueWith(devices, opts, progress, onDevice, onNVR)
		cancelled := ctx.Err() != nil
		a.post(func() {
			if !a.isCurrentSeq(seq) {
				return
			}
			if cancelled {
				a.finishScanCancelled()
				return
			}
			a.reports.Set(reps)
			if len(reps) > 0 {
				idx := pickInitialReportIndex(reps)
				a.finishScan(&reps[idx])
			} else {
				a.finishScan(nil)
			}
		})
	}()
}

func pickInitialReportIndex(reps []model.Report) int {
	for i, r := range reps {
		if r.Error != "" || r.Health.Status == "严重" || r.Health.Status == "故障" || r.Health.Status == "异常" {
			return i
		}
	}
	for i, r := range reps {
		if r.Health.Status == model.StatusWarn {
			return i
		}
	}
	return 0
}

func (a *App) closeScanDone() {
	a.scanMu.Lock()
	ch := a.scanDone
	a.scanMu.Unlock()
	if ch == nil {
		return
	}
	select {
	case <-ch:
	default:
		close(ch)
	}
}

func (a *App) closeScanDoneIfSeq(seq int) {
	a.scanMu.Lock()
	if a.scanSeq != seq || a.scanDone == nil {
		a.scanMu.Unlock()
		return
	}
	ch := a.scanDone
	a.scanMu.Unlock()
	select {
	case <-ch:
	default:
		close(ch)
	}
}

func (a *App) finishScanCancelled() {
	a.flushLogsSync()
	a.scanning.Set(false)
	a.scanMu.Lock()
	a.cancelScan = nil
	a.scanMu.Unlock()
	a.progressLabel.Set("巡检已取消")
	a.logf("巡检已取消", "warn")
	a.closeScanDone()
}

// Shutdown persists UI settings and cancels any active scan so child processes
// (such as ffmpeg) are stopped before the desktop app exits.
func (a *App) Shutdown() {
	a.cancelRunning()
	a.cancelSettingsTimer()
	a.flushLogsSync()
	if a.settingsOpen.Peek() {
		a.saveProfile()
	}
	a.SaveSettings()
}

func (a *App) finishScan(rep *model.Report) {
	a.flushLogsSync()
	a.scanning.Set(false)
	a.scanMu.Lock()
	a.cancelScan = nil
	seq := a.scanSeq
	a.scanMu.Unlock()
	a.progress.Set(1)
	if rep == nil {
		a.progressLabel.Set("巡检结束")
		a.closeScanDone()
		return
	}
	allReps := a.reports.Peek()
	a.report.Set(rep)
	a.resultDevice.Set(reportChoiceLabel(*rep, allReps))
	if len(rep.Records) > 0 {
		a.selectedRecKey.Set(recordKey(rep.Records[0]))
	} else {
		a.selectedRecKey.Set("")
	}
	if rep.Error != "" {
		a.progressLabel.Set("巡检失败")
		a.logf(rep.Error, "error")
	} else {
		a.progressLabel.Set("巡检完成")
		a.logf(fmt.Sprintf("巡检完成：%s（健康 %s）", rep.DeviceName, rep.Health.Status), levelForHealth(rep.Health.Status))
	}
	reports := allReps
	if len(reports) == 0 {
		reports = []model.Report{*rep}
	}
	savedPaths := make(map[string]string, len(reports))
	var toDiff []model.Report
	for i := range reports {
		if reports[i].Error != "" {
			continue
		}
		if p := a.saveHistory(&reports[i]); p != "" {
			savedPaths[reports[i].IP] = p
		}
		toDiff = append(toDiff, reports[i])
	}
	a.diffs.Set(map[string]*history.Diff{})
	a.diff.Set(nil)
	if len(toDiff) > 0 {
		go func() {
			diffs := make(map[string]*history.Diff, len(toDiff))
			for _, r := range toDiff {
				prev, err := history.LatestForDeviceExcept(r.IP, savedPaths[r.IP])
				if err != nil || prev == nil {
					continue
				}
				d := history.Compare(*prev, r)
				diffs[r.IP] = &d
			}
			a.post(func() {
				if !a.isCurrentSeq(seq) || len(diffs) == 0 {
					return
				}
				a.diffs.Set(diffs)
				if cur := a.report.Peek(); cur != nil {
					a.diff.Set(diffs[cur.IP])
				}
			})
		}()
	}
	a.recordLastHealth()
	a.saveSettings()
	a.closeScanDone()
}

// ScanDone is closed when the current scan finishes (tests use it to wait).
func (a *App) ScanDone() <-chan struct{} {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	return a.scanDone
}

// DiffFor returns the last published comparison for a device.
func (a *App) DiffFor(ip string) *history.Diff {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if m := a.diffs.Peek(); m != nil {
		return m[ip]
	}
	return nil
}

func (a *App) recordLastHealth() {
	cur := maps.Clone(a.lastHealth.Peek())
	if cur == nil {
		cur = map[string]string{}
	}
	reps := a.reports.Peek()
	if len(reps) == 0 {
		if r := a.report.Peek(); r != nil {
			reps = []model.Report{*r}
		}
	}
	for _, r := range reps {
		if r.IP == "" {
			continue
		}
		status := r.Health.Status
		if r.Error != "" {
			status = "严重"
		}
		if status == "" {
			status = "未知"
		}
		cur[r.IP] = status
	}
	a.lastHealth.Set(cur)
}

func (a *App) cancelRunning() {
	a.scanMu.Lock()
	cancel := a.cancelScan
	a.scanMu.Unlock()
	if cancel != nil {
		cancel()
		a.logf("已请求取消巡检…", "warn")
	}
}

func recordKey(r model.Record) string {
	return r.TrackID + "|" + r.Channel
}

func (a *App) selectedRecord() (model.Record, bool) {
	rep := a.report.Peek()
	if rep == nil {
		return model.Record{}, false
	}
	key := a.selectedRecKey.Peek()
	if key == "" {
		return model.Record{}, false
	}
	for _, r := range rep.Records {
		if recordKey(r) == key {
			return r, true
		}
	}
	return model.Record{}, false
}

// runSingleCheck re-probes the selected table row.
func (a *App) runSingleCheck() {
	if a.scanning.Peek() || a.singleCheck.Peek() {
		return
	}
	rep := a.report.Peek()
	if rep == nil {
		return
	}
	rec, ok := a.selectedRecord()
	if !ok {
		a.logf("请先在通道表中选择一行", "warn")
		return
	}
	dev, ok := a.deviceForReport(*rep)
	if !ok {
		a.logf("当前结果对应的设备不在档案中", "error")
		return
	}
	recs := []model.Record{rec}
	opts := a.options()
	targetIP := rep.IP
	ctx, cancel := context.WithCancel(context.Background())
	a.scanMu.Lock()
	a.cancelScan = cancel
	seq := a.scanSeq
	a.scanMu.Unlock()
	a.singleCheck.Set(true)
	a.logf("开始单路抽检："+rec.Name, "step")
	go func() {
		defer cancel()
		defer func() {
			if r := recover(); r != nil {
				a.post(func() {
					if !a.isCurrentSeq(seq) {
						return
					}
					a.flushLogsSync()
					a.scanning.Set(false)
					a.singleCheck.Set(false)
					a.clearCancelScanIfSeq(seq)
					a.logf(fmt.Sprintf("巡检异常终止: %v", r), "error")
				})
			}
		}()
		progress := func(p model.Progress) {
			if p.Message != "" {
				a.logFromWorker(p.Message, "info")
			}
			a.post(func() {
				if !a.isCurrentSeq(seq) {
					return
				}
				a.progress.Set(p.Overall)
				a.progressLabel.Set(p.Message)
			})
		}
		onNVR := func(n *scan.NVR) {
			n.SetContext(ctx)
		}
		updated, err := a.runner.RunSingleAVWith(recs, dev, opts, progress, onNVR)
		cancelled := ctx.Err() != nil
		a.post(func() {
			if !a.isCurrentSeq(seq) {
				return
			}
			a.flushLogsSync()
			a.singleCheck.Set(false)
			a.clearCancelScanIfSeq(seq)
			if cancelled {
				a.progressLabel.Set("单路抽检已取消")
				a.logf("单路抽检已取消", "warn")
				return
			}
			if err != nil {
				a.logf("单路抽检失败: "+err.Error(), "error")
				return
			}
			if cur := a.report.Peek(); cur != nil && cur.IP == targetIP {
				next := a.applyRecordUpdates(*cur, updated)
				a.report.Set(&next)
				if det := a.detailRec.Peek(); det != nil {
					dk := recordKey(*det)
					for _, u := range updated {
						if dk == recordKey(u) {
							uCopy := u
							a.detailRec.Set(&uCopy)
						}
					}
				}
			}
			allReps := slices.Clone(a.reports.Peek())
			for i := range allReps {
				if allReps[i].IP == targetIP {
					allReps[i] = a.applyRecordUpdates(allReps[i], updated)
				}
			}
			a.reports.Set(allReps)
			a.recordLastHealth()
			a.logf("单路抽检完成："+rec.Name, "ok")
		})
	}()
}

func (a *App) applyRecordUpdates(r model.Report, updated []model.Record) model.Report {
	r.Records = slices.Clone(r.Records)
	for _, u := range updated {
		uk := recordKey(u)
		for i := range r.Records {
			if recordKey(r.Records[i]) == uk {
				r.Records[i] = u
			}
		}
	}
	r.DeepAVCheck = true
	r.Health = health.Summarize(r.Cameras, r.Records, r.Drives, r.DiskOverwrite, r.DeepAVCheck)
	return r
}

func (a *App) deviceForReport(rep model.Report) (model.Device, bool) {
	for _, d := range a.devices.Peek() {
		if d.IP == rep.IP {
			return d, true
		}
	}
	return model.Device{}, false
}

func (a *App) saveHistory(rep *model.Report) string {
	if rep == nil || rep.Error != "" {
		return ""
	}
	path, err := history.SaveReport(*rep)
	if err != nil {
		a.logf("归档巡检报告失败: "+err.Error(), "warn")
		return ""
	}
	return path
}

func (a *App) openHistory() {
	list, err := history.ListReports()
	if err != nil {
		a.logf("读取历史报告失败: "+err.Error(), "error")
		return
	}
	a.historyList.Set(list)
	a.historySelPath.Set("")
	a.historyOpen.Set(true)
}

const (
	maxLogLines    = 5000
	logFlushPeriod = 50 * time.Millisecond
)

func (a *App) logf(text, level string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	a.logMu.Lock()
	if a.logFlushTimer != nil {
		a.logFlushTimer.Stop()
		a.logFlushTimer = nil
	}
	a.nextLogID++
	id := a.nextLogID
	batch := append(a.logBuf, logLine{ID: id, Text: text, Level: level})
	a.logBuf = nil
	a.logMu.Unlock()
	a.appendLogs(batch)
}

func (a *App) logFromWorker(text, level string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	a.logMu.Lock()
	a.nextLogID++
	a.logBuf = append(a.logBuf, logLine{ID: a.nextLogID, Text: text, Level: level})
	if a.logFlushTimer == nil {
		a.logFlushTimer = time.AfterFunc(logFlushPeriod, a.flushLogBuffer)
	}
	a.logMu.Unlock()
}

func (a *App) flushLogBuffer() {
	a.logMu.Lock()
	if a.logFlushTimer != nil {
		a.logFlushTimer.Stop()
		a.logFlushTimer = nil
	}
	batch := a.logBuf
	a.logBuf = nil
	a.logMu.Unlock()
	if len(batch) == 0 {
		return
	}
	a.post(func() { a.appendLogs(batch) })
}

func (a *App) clearLogs() {
	a.logMu.Lock()
	if a.logFlushTimer != nil {
		a.logFlushTimer.Stop()
		a.logFlushTimer = nil
	}
	a.logBuf = nil
	a.logMu.Unlock()
	a.logs.Set(nil)
}

func (a *App) flushLogsSync() {
	a.logMu.Lock()
	if a.logFlushTimer != nil {
		a.logFlushTimer.Stop()
		a.logFlushTimer = nil
	}
	batch := a.logBuf
	a.logBuf = nil
	a.logMu.Unlock()
	a.appendLogs(batch)
}

func (a *App) appendLogs(lines []logLine) {
	if len(lines) == 0 {
		return
	}
	cur := a.logs.Peek()
	total := len(cur) + len(lines)
	if total > maxLogLines {
		keepOld := max(0, maxLogLines-len(lines))
		startOld := len(cur) - keepOld
		startNew := max(0, len(lines)-maxLogLines)
		next := make([]logLine, 0, maxLogLines)
		next = append(next, cur[startOld:]...)
		next = append(next, lines[startNew:]...)
		a.logs.Set(next)
		return
	}
	next := make([]logLine, 0, total)
	next = append(next, cur...)
	next = append(next, lines...)
	a.logs.Set(next)
}

func (a *App) post(fn func()) {
	if a.postFn != nil {
		a.postFn(fn)
		return
	}
	if w := a.getWindow(); w != nil {
		w.Update(fn)
		return
	}
	if c := a.getUIContext(); c != nil {
		c.Post(fn)
		return
	}
	a.postMu.Lock()
	defer a.postMu.Unlock()
	fn()
}

func settingsFile() string { return filepath.Join(config.AppDataDir(), "ui_settings.json") }

func (a *App) loadSettings() {
	data, err := os.ReadFile(settingsFile())
	if err != nil {
		return
	}
	var st Settings
	if json.Unmarshal(data, &st) == nil {
		a.settingsMu.Lock()
		a.settings = st
		a.settingsMu.Unlock()
		if st.SideWidth > 200 && st.SideWidth < 700 {
			a.sideWidth.Set(st.SideWidth)
		}
		if st.Theme != "" {
			a.themeMode.Set(st.Theme)
		}
		if len(st.ColumnsOrder) > 0 || len(st.ColumnsWidth) > 0 {
			a.tableLayout.Set(ui.TableLayout{Order: st.ColumnsOrder, Widths: st.ColumnsWidth})
		}
	}
}

func (a *App) scheduleSaveSettings(c *ui.Context) {
	a.settingsMu.Lock()
	if a.settingsCancel != nil {
		a.settingsCancel()
		a.settingsCancel = nil
	}
	a.settingsCancel = c.After(250*time.Millisecond, func() {
		a.settingsMu.Lock()
		a.settingsCancel = nil
		a.settingsMu.Unlock()
		a.saveSettings()
	})
	a.settingsMu.Unlock()
}

func (a *App) cancelSettingsTimer() {
	a.settingsMu.Lock()
	if a.settingsCancel != nil {
		a.settingsCancel()
		a.settingsCancel = nil
	}
	a.settingsMu.Unlock()
}

// SaveSettings persists UI state; called from the app's quit hook.
func (a *App) SaveSettings() {
	a.cancelSettingsTimer()
	a.saveSettings()
}

func (a *App) saveSettings() {
	theme := a.themeMode.Peek()
	sideW := a.sideWidth.Peek()
	lastTarget := a.target.Peek()
	layout := a.tableLayout.Peek()

	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	a.settings.Theme = theme
	a.settings.SideWidth = sideW
	a.settings.LastTarget = lastTarget
	a.settings.ColumnsOrder = slices.Clone(layout.Order)
	a.settings.ColumnsWidth = maps.Clone(layout.Widths)
	data, err := json.MarshalIndent(a.settings, "", "  ")
	if err != nil {
		return
	}
	_ = writeFileAtomic(settingsFile(), data, 0o600)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".ui-settings-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if runtime.GOOS != "windows" && mode != 0 {
		if err := os.Chmod(tmpName, mode); err != nil {
			return err
		}
	}
	return os.Rename(tmpName, path)
}

// --- small helpers shared by the panels ---

func deviceName(d model.Device, i int) string {
	if strings.TrimSpace(d.Name) != "" {
		return d.Name
	}
	return fmt.Sprintf("设备%d", i+1)
}

func lookbackMinutes(value float64, unit string) int {
	if value <= 0 {
		value = 60
	}
	switch unit {
	case "小时":
		return int(value * 60)
	case "天":
		return int(value * 24 * 60)
	default:
		return int(value)
	}
}

func unitKey(unit string) string {
	switch unit {
	case "小时":
		return "hour"
	case "天":
		return "day"
	default:
		return "minute"
	}
}

func progressLevel(phase string) string {
	switch phase {
	case "disk", "av":
		return "step"
	default:
		return "info"
	}
}

func levelForHealth(status string) string {
	switch status {
	case "良好":
		return "ok"
	case "警告":
		return "warn"
	case "严重":
		return "error"
	default:
		return "info"
	}
}

// ffmpegAvailable reports whether the bundled/PATH ffmpeg tools exist.
func (a *App) ffmpegAvailable() bool {
	a.ffmpegOnce.Do(func() {
		t := util.Tools()
		a.ffmpegOK = t["ffmpeg"] != "" && t["ffprobe"] != ""
	})
	return a.ffmpegOK
}

func formatPercent(v float64) string {
	return strconv.FormatFloat(v*100, 'f', 0, 64) + "%"
}
