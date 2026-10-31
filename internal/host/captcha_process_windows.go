package host

import (
	"os/exec"
	"syscall"
)

func hideCaptchaWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
