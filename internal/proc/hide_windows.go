//go:build windows

package proc

import (
	"os/exec"
	"syscall"
)

// HideWindow prevents console child processes (ffmpeg, ffprobe, yt-dlp, powershell)
// from flashing CMD windows when BioPlayout.exe runs in GUI mode (-H=windowsgui).
func HideWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
