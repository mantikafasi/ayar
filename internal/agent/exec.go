package agent

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"time"
)

// Result is how one command run went.
type Result struct {
	Output    []byte // combined stdout and stderr, at most MaxOutput bytes
	Truncated bool
	ExitCode  int // -1 if it didn't exit normally
	TimedOut  bool
	Duration  time.Duration
	Err       error // nil when the command exited 0
}

// OK reports whether the command exited 0 in time.
func (r Result) OK() bool { return r.Err == nil }

// Summary is a short line like "exit 0 after 1.2s".
func (r Result) Summary() string {
	d := r.Duration.Round(time.Millisecond)
	switch {
	case r.TimedOut:
		return fmt.Sprintf("timed out after %s and was killed", d)
	case r.Err == nil:
		return fmt.Sprintf("exit 0 after %s", d)
	case r.ExitCode > 0:
		return fmt.Sprintf("exit %d after %s", r.ExitCode, d)
	default:
		return fmt.Sprintf("failed after %s: %v", d, r.Err)
	}
}

// OutputText returns the output, with a note when it was cut.
func (r Result) OutputText() string {
	if r.Truncated {
		return string(r.Output) + fmt.Sprintf("\n[output cut at %d KiB]\n", MaxOutput>>10)
	}
	return string(r.Output)
}

// capBuffer keeps the first max bytes written to it and drops the rest.
type capBuffer struct {
	mu        sync.Mutex
	buf       []byte
	max       int
	truncated bool
}

func (b *capBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	room := b.max - len(b.buf)
	if room < len(p) {
		b.truncated = true
		if room > 0 {
			b.buf = append(b.buf, p[:room]...)
		}
		return len(p), nil
	}
	b.buf = append(b.buf, p...)
	return len(p), nil
}

// RunCommand runs argv directly (no shell) with env in dir, killing it (and
// any children in its process group) after timeout or when ctx ends.
func RunCommand(ctx context.Context, argv []string, dir string, env []string, timeout time.Duration) Result {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = env
	out := &capBuffer{max: MaxOutput}
	cmd.Stdout = out
	cmd.Stderr = out
	setProcessGroup(cmd)
	// After the kill, don't wait forever for grandchildren holding the pipes.
	cmd.WaitDelay = 2 * time.Second

	start := time.Now()
	err := cmd.Run()
	r := Result{Duration: time.Since(start), ExitCode: -1, Err: err}
	out.mu.Lock()
	r.Output, r.Truncated = out.buf, out.truncated
	out.mu.Unlock()
	if cmd.ProcessState != nil {
		r.ExitCode = cmd.ProcessState.ExitCode()
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		r.TimedOut = true
		r.Err = fmt.Errorf("timed out after %s", timeout)
	}
	if r.ExitCode == 0 && r.Err != nil && errors.Is(r.Err, exec.ErrWaitDelay) {
		r.Err = nil // exited 0; a child kept the output open a little longer
	}
	return r
}
