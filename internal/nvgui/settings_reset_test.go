package nvgui

import (
	"reflect"
	"testing"

	"nvrstatus/internal/model"
)

func TestResetScanOptionsRestoresBothFormAndFlags(t *testing.T) {
	app := newTestApp(t)
	app.applyOptions(model.ScanOptions{
		Lookback: 240, LookbackUnit: "hour", Workers: 3, DeviceWorkers: 4,
		NoSearch: true, DeepAVCheck: true, AVSave: true, AVSaveRoot: "/tmp/samples",
		AVSeconds: 11, AVWorkers: 3, AVLimit: 7, SilenceDB: -42,
		BusyStart: 3, BusyEnd: 7, BusyDaysAgo: 5,
	})

	app.resetScanOptions()

	if got, want := app.options(), model.DefaultScanOptions(); !reflect.DeepEqual(got, want) {
		t.Fatalf("options after reset differ:\n got  %+v\n want %+v", got, want)
	}
	if app.lookbackUnit.Peek() != "分钟" {
		t.Fatalf("lookback unit left at %q, want 分钟", app.lookbackUnit.Peek())
	}
	if app.workers.Peek() != 8 || app.avSeconds.Peek() != 6 || app.silenceDB.Peek() != -80 {
		t.Fatalf("form numbers were not reset: workers=%v avSeconds=%v silenceDB=%v",
			app.workers.Peek(), app.avSeconds.Peek(), app.silenceDB.Peek())
	}
	if app.saveRoot.Peek() != "" {
		t.Fatalf("save root left at %q, want empty", app.saveRoot.Peek())
	}
}
