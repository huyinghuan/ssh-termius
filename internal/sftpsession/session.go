package sftpsession

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"

	"github.com/pkg/sftp"

	"sshtui/internal/host"
	"sshtui/internal/openssh"
)

const handshakeTimeout = 15 * time.Second

// Session is a live SFTP subsystem running over an OpenSSH ControlMaster.
type Session struct {
	Host   host.Entry
	Client *sftp.Client

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr *syncBuffer
	waitCh chan error

	closeOnce sync.Once
	closeErr  error
}

// Open starts `ssh -s sftp` and performs the SFTP handshake.
func Open(ctx context.Context, master *openssh.Manager, entry host.Entry) (*Session, error) {
	if !master.Check(entry.Alias) {
		return nil, openssh.ErrNoMaster
	}

	cmd := master.SFTPCommand(entry.Alias)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("open sftp stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("open sftp stdout: %w", err)
	}
	stderr := &syncBuffer{}
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("start sftp subsystem: %w", err)
	}

	s := &Session{
		Host:   entry,
		cmd:    cmd,
		stdin:  stdin,
		stdout: stdout,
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
		client, err := sftp.NewClientPipe(stdout, stdin,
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
		return nil, fmt.Errorf("SFTP handshake timed out%s", stderrTail(stderr))
	}
}

// Close closes the SFTP client and the ssh subsystem process.
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		if s.Client != nil {
			_ = s.Client.Close()
		}
		_ = s.stdin.Close()
		_ = s.stdout.Close()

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

func stderrTail(buf *syncBuffer) string {
	msg := buf.String()
	if msg == "" {
		return ""
	}
	if len(msg) > 500 {
		msg = msg[len(msg)-500:]
	}
	return ": " + msg
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
