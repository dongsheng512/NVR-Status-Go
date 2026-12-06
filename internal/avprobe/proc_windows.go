//go:build windows

package avprobe

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

// configureProcGroup hides the console window when the GUI invokes
// ffmpeg.exe/ffprobe.exe on Windows so deep AV checks do not flash black
// terminal windows.
func configureProcGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
}
