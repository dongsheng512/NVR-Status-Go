//go:build !unix

package avprobe

import "os/exec"

func configureProcGroup(_ *exec.Cmd) {}
