package nvgui

import "testing"

func TestSyncFormFromOptionsNormalizesSaveImpliesDeep(t *testing.T) {
	app := newTestApp(t)
	opts := app.options()
	opts.AVSave = true
	opts.DeepAVCheck = false
	app.applyOptions(opts)
	if app.modeSeg.Peek() != 1 {
		t.Fatalf("modeSeg = %d after sync; AVSave should imply deep (1)", app.modeSeg.Peek())
	}
	if !app.options().DeepAVCheck {
		t.Fatalf("options() still reports deep off")
	}
}
