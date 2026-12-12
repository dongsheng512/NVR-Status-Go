package nvgui

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
)

// A scan streams lines into the sidebar while it runs, so the view has to keep
// up with the end on its own. Scrolling up has to win, though: otherwise the
// log would yank itself away from under someone reading it.
func TestLogFollowsItsEndUntilTheUserScrollsUp(t *testing.T) {
	app := newTestApp(t)
	app.logExpanded.Set(true)
	for i := 0; i < 400; i++ {
		app.logf(fmt.Sprintf("第 %d 行：通道 1 录像正常", i), "")
	}

	tt := ui.NewTester(app.View, 1000, 700)
	t.Cleanup(tt.Close)
	tt.Frame()

	if app.logList == nil {
		t.Fatal("logList was not mounted")
	}
	if !app.logList.AtEnd() {
		t.Fatal("view did not start/follow at the end")
	}

	// Scrolling up must unpin FollowEnd and keep the user's position even as
	// new lines arrive.
	if !app.logList.ScrollBy(-200) {
		t.Fatal("log did not overflow or scroll up")
	}
	tt.Frame()
	if app.logList.AtEnd() {
		t.Fatal("expected AtEnd() == false after scrolling up")
	}

	app.logf("第 401 行：追加新日志", "info")
	tt.Frame()
	if app.logList.AtEnd() {
		t.Fatal("appending a log line yanked scroll back to the end")
	}

	app.logList.ScrollToEnd()
	tt.Frame()
	if !app.logList.AtEnd() {
		t.Fatal("ScrollToEnd() did not return to the end")
	}
	assertCleanReactivity(t, tt)
}
