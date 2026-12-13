package sftpsession

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"

	"sshtui/internal/host"
	"sshtui/internal/openssh"
)

const (
	handshakeTimeout = 15 * time.Second
	maxStderrBytes   = 4096
)

// Session is a live SFTP subsystem running over an OpenSSH ControlMaster.
type Session struct {
	Host   host.Entry
	Client *sftp.Client

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr *tailBuffer
	waitCh chan error

	closeOnce sync.Once
	closeErr  error
}

// Open starts `ssh -s sftp` and performs the SFTP handshake.
func Open(ctx context.Context, master *openssh.Manager, entry host.Entry) (*Session, error) {
	if !master.Check(entry.Alias) {
		return nil, openssh.ErrNoMaster
	}

	cmd, err := master.SFTPCommand(entry.Alias)
	if err != nil {
		return nil, fmt.Errorf("build sftp command: %w", err)
	}
	return openCommand(ctx, cmd, entry)
}

func openCommand(ctx context.Context, cmd *exec.Cmd, entry host.Entry) (*Session, error) {
	// Manage pipes directly via os.Pipe instead of cmd.StdinPipe/StdoutPipe so
	// cmd.Wait never races with sftp.Client reading from stdout or Close()
	// closing the parent ends.
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("open sftp stdin pipe: %w", err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		return nil, fmt.Errorf("open sftp stdout pipe: %w", err)
	}

	stderr := newTailBuffer(maxStderrBytes)
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.Stderr = stderr
	// A helper can inherit stderr and keep the copy goroutine alive after
	// ssh exits. Bound the drain so cmd.Wait can finish during cancellation.
	cmd.WaitDelay = 500 * time.Millisecond

	if err := cmd.Start(); err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return nil, fmt.Errorf("start sftp subsystem: %w", err)
	}
	// Close child ends in the parent immediately so EOF propagates cleanly.
	_ = stdinR.Close()
	_ = stdoutW.Close()

	s := &Session{
		Host:   entry,
		cmd:    cmd,
		stdin:  stdinW,
		stdout: stdoutR,
		stderr: stderr,
		waitCh: make(chan error, 1),
	}
	go func() { s.waitCh <- cmd.Wait() }()

	handshakeCtx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()

	type result struct {
		client *sftp.Client
		err    error
	}
	done := make(chan result, 1)
	go func() {
		client, err := sftp.NewClientPipe(stdoutR, stdinW,
			sftp.UseConcurrentWrites(true),
			sftp.MaxConcurrentRequestsPerFile(64),
		)
		done <- result{client: client, err: err}
	}()

	select {
	case res := <-done:
		if res.err != nil {
			_ = s.Close()
			return nil, fmt.Errorf("SFTP handshake failed: %w%s", res.err, stderrTail(stderr))
		}
		s.Client = res.client
		return s, nil
	case <-handshakeCtx.Done():
		_ = s.Close()
		// Wait for NewClientPipe to unwind after pipes/process close and clean
		// up any client if it raced with the timeout.
		if res := <-done; res.client != nil {
			_ = res.client.Close()
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("SFTP handshake canceled: %w%s", ctx.Err(), stderrTail(stderr))
		}
		return nil, fmt.Errorf("SFTP handshake timed out%s", stderrTail(stderr))
	}
}

// Close closes the SFTP client and the ssh subsystem process.
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		// Close pipes before s.Client.Close() so clientConn.recv() unblocks
		// immediately even if the remote ssh process is hung on a dead link.
		_ = s.stdin.Close()
		_ = s.stdout.Close()
		if s.Client != nil {
			_ = s.Client.Close()
		}

		select {
		case <-s.waitCh:
		case <-time.After(time.Second):
			if s.cmd.Process != nil {
				_ = s.cmd.Process.Kill()
			}
			<-s.waitCh
		}
		s.closeErr = nil
	})
	return s.closeErr
}

func stderrTail(buf *tailBuffer) string {
	msg := strings.TrimSpace(buf.String())
	if msg == "" {
		return ""
	}
	if len(msg) > 500 {
		msg = msg[len(msg)-500:]
	}
	return ": " + msg
}

// tailBuffer keeps at most max bytes of the most recent writes.
type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func newTailBuffer(maxBytes int) *tailBuffer {
	return &tailBuffer{max: maxBytes}
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.max <= 0 {
		return len(p), nil
	}
	if len(p) >= b.max {
		b.buf = append(b.buf[:0], p[len(p)-b.max:]...)
		return len(p), nil
	}
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		excess := len(b.buf) - b.max
		copy(b.buf, b.buf[excess:])
		b.buf = b.buf[:b.max]
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}
