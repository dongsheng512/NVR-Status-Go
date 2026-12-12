package nvgui

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo"
)

func TestPickSaveRootUsesFolderDialog(t *testing.T) {
	app := newTestApp(t)
	app.saveRoot.Set("/tmp/previous")

	old := openFolderDialog
	defer func() { openFolderDialog = old }()
	var opts mygo.OpenDialogOptions
	openFolderDialog = func(o mygo.OpenDialogOptions) ([]string, error) {
		opts = o
		return []string{"/tmp/chosen"}, nil
	}

	app.pickSaveRoot("/tmp/previous")
	if !opts.Directory || !opts.CreateDirectories {
		t.Fatalf("not a folder picker: %+v", opts)
	}
	if opts.DefaultPath != "/tmp/previous" {
		t.Fatalf("DefaultPath = %q", opts.DefaultPath)
	}
	if app.saveRoot.Peek() != "/tmp/chosen" || app.options().AVSaveRoot != "/tmp/chosen" {
		t.Fatalf("chosen path not applied: %q / %q", app.saveRoot.Peek(), app.options().AVSaveRoot)
	}
}

func TestPickSaveRootCancelAndErrorLeavePathAlone(t *testing.T) {
	app := newTestApp(t)
	app.saveRoot.Set("/tmp/keep")
	old := openFolderDialog
	defer func() { openFolderDialog = old }()

	openFolderDialog = func(mygo.OpenDialogOptions) ([]string, error) { return nil, nil }
	app.pickSaveRoot("/tmp/keep")
	openFolderDialog = func(mygo.OpenDialogOptions) ([]string, error) { return nil, errors.New("dialog failed") }
	app.pickSaveRoot("/tmp/keep")
	if app.saveRoot.Peek() != "/tmp/keep" {
		t.Fatalf("cancel/error changed the path to %q", app.saveRoot.Peek())
	}
}

func TestApplySaveRoot(t *testing.T) {
	app := newTestApp(t)

	app.applySaveRoot("")
	if app.saveRoot.Peek() != "" {
		t.Fatalf("cancel changed saveRoot to %q", app.saveRoot.Peek())
	}

	app.applySaveRoot("/tmp/av_samples")
	if app.saveRoot.Peek() != "/tmp/av_samples" {
		t.Fatalf("saveRoot = %q", app.saveRoot.Peek())
	}
	if got := app.options().AVSaveRoot; got != "/tmp/av_samples" {
		t.Fatalf("AVSaveRoot = %q, want the chosen folder", got)
	}
	found := false
	for _, l := range app.logs.Peek() {
		if strings.Contains(l.Text, "已设置保存目录") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no feedback log line; logs = %v", app.logs.Peek())
	}

	app.applySaveRoot("")
	if app.saveRoot.Peek() != "/tmp/av_samples" {
		t.Fatalf("second cancel wiped the choice: %q", app.saveRoot.Peek())
	}
}
