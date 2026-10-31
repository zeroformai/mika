//go:build !windows

package host

import "os/exec"

func hideCaptchaWindow(cmd *exec.Cmd) {}
