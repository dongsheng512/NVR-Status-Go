//go:build !unix && !windows

package avprobe

import "os/exec"

func configureProcGroup(_ *exec.Cmd) {}
