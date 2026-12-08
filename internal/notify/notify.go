// Package notify runs the outbound channel scripts: text on stdin,
// identity via env, no argv; cwd is the script's dir; a hard timeout backs
// the script's own discipline (spec §4.7 notify contract). The hub never
// knows what a channel is — scripts do all delivery.
package notify

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Timeout is the hard cap on one channel script run; the script is killed
// past it and the send counts as failed.
const Timeout = 30 * time.Second

// detailCap bounds the diagnostic output echoed back to the caller and
// stored in the event log.
const detailCap = 4096

// Run executes one channel script and returns its combined output
// (truncated). A non-zero exit, a missing script or a timeout yields an
// error; stdout is never delivered to the user — scripts do the delivering.
func Run(script, channel, task, text string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/bash", script)
	cmd.Dir = filepath.Dir(script)
	// finding #16: kill the whole process group on timeout, or grandchildren
	// (curl & co) would survive and still deliver after the 502
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		return cmd.Process.Kill()
	}
	cmd.Stdin = strings.NewReader(text)
	cmd.Env = append(os.Environ(), "HERD_CHANNEL="+channel, "HERD_TASK="+task)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	detail := out.String()
	if len(detail) > detailCap {
		detail = detail[:detailCap]
	}
	return detail, err
}
