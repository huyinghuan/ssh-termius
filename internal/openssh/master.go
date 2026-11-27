package openssh

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"sshtui/internal/appconfig"
)

const (
	fastAuthTimeout = 20 * time.Second
	checkTimeout    = 3 * time.Second
	socketWait      = 3 * time.Second
)

// Manager owns per-process OpenSSH ControlMaster sockets.
type Manager struct {
	sshBinary string
	sshConfig string
	useConfig bool
	persist   string

	dir string

	mu      sync.Mutex
	masters map[string]masterState
}

type masterState struct {
	alias  string
	socket string
}

// NewManager creates a private control-socket directory under /tmp.
func NewManager(cfg appconfig.Config) (*Manager, error) {
	binary := cfg.SSHBinary
	if binary == "" {
		binary = "ssh"
	}
	if _, err := exec.LookPath(binary); err != nil {
		return nil, fmt.Errorf("find ssh binary %q: %w", binary, err)
	}
	dir, err := os.MkdirTemp("/tmp", fmt.Sprintf("sshtui-%d-", os.Getuid()))
	if err != nil {
		return nil, fmt.Errorf("create control socket directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("secure control socket directory: %w", err)
	}
	persist := cfg.SFTP.ControlPersist
	if persist == "" {
		persist = "10m"
	}
	return &Manager{
		sshBinary: binary,
		sshConfig: cfg.SSHConfig,
		useConfig: cfg.SSHConfigExplicit,
		persist:   persist,
		dir:       dir,
		masters:   make(map[string]masterState),
	}, nil
}

// Socket returns the control socket path for an alias.
func (m *Manager) Socket(alias string) string {
	sum := sha256.Sum256([]byte(m.sshConfig + "\x00" + alias))
	return filepath.Join(m.dir, fmt.Sprintf("%x.sock", sum[:8]))
}

func (m *Manager) baseArgs() []string {
	args := make([]string, 0, 12)
	if m.useConfig && m.sshConfig != "" {
		args = append(args, "-F", m.sshConfig)
	}
	return args
}

// EnsureFast attempts to establish a master without a terminal. Any password,
// passphrase, or host-key prompt is disabled. Callers should fall back to
// InteractiveCommand when this returns an error.
func (m *Manager) EnsureFast(alias string) error {
	if m.Check(alias) {
		m.track(alias)
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), fastAuthTimeout)
	defer cancel()

	args := m.masterArgs(alias, true)
	cmd := exec.CommandContext(ctx, m.sshBinary, args...)
	cmd.Env = append(os.Environ(), "SSH_ASKPASS_REQUIRE=never")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if ctx.Err() != nil {
		return fmt.Errorf("establish master for %s timed out", alias)
	}
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("establish master for %s: %s", alias, msg)
	}
	m.track(alias)
	if err := m.waitForMaster(alias); err != nil {
		return err
	}
	return nil
}

// InteractiveCommand returns a command that can be run with tea.ExecProcess so
// the user can answer password/OTP/host-key prompts in the terminal.
func (m *Manager) InteractiveCommand(alias string) *exec.Cmd {
	m.track(alias)
	cmd := exec.Command(m.sshBinary, m.masterArgs(alias, false)...)
	cmd.Env = os.Environ()
	return cmd
}

// SFTPCommand builds the `ssh -s sftp` subprocess command that reuses the
// master socket. Its stdout/stdin are wired to pkg/sftp.
func (m *Manager) SFTPCommand(alias string) *exec.Cmd {
	args := m.baseArgs()
	socket := m.Socket(alias)
	args = append(args,
		"-S", socket,
		"-T",
		"-o", "BatchMode=yes",
		"-o", "LogLevel=ERROR",
		"-s", alias, "sftp",
	)
	return exec.Command(m.sshBinary, args...)
}

func (m *Manager) masterArgs(alias string, batch bool) []string {
	args := m.baseArgs()
	socket := m.Socket(alias)
	args = append(args,
		"-M",
		"-S", socket,
		"-o", "ControlMaster=yes",
		"-o", "ControlPath="+socket,
		"-o", "ControlPersist="+m.persist,
	)
	if batch {
		args = append(args, "-o", "BatchMode=yes")
	}
	args = append(args, "-f", alias, "true")
	return args
}

// Check reports whether a live master exists for alias.
func (m *Manager) Check(alias string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	args := append(m.baseArgs(), "-S", m.Socket(alias), "-o", "BatchMode=yes", "-O", "check", alias)
	cmd := exec.CommandContext(ctx, m.sshBinary, args...)
	cmd.Stdout = nil
	cmd.Stderr = nil
	return cmd.Run() == nil
}

func (m *Manager) waitForMaster(alias string) error {
	deadline := time.Now().Add(socketWait)
	for time.Now().Before(deadline) {
		if m.Check(alias) {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("master for %s did not become ready", alias)
}

func (m *Manager) track(alias string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.masters[alias]; !ok {
		m.masters[alias] = masterState{alias: alias, socket: m.Socket(alias)}
	}
}

// Close terminates one master.
func (m *Manager) Close(alias string) error {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	args := append(m.baseArgs(), "-S", m.Socket(alias), "-O", "exit", alias)
	cmd := exec.CommandContext(ctx, m.sshBinary, args...)
	_ = cmd.Run() // exit is best-effort; stale sockets are also removed below.

	m.mu.Lock()
	delete(m.masters, alias)
	m.mu.Unlock()
	_ = os.Remove(m.Socket(alias))
	return nil
}

// CloseAll terminates every tracked master and removes the socket directory.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	aliases := make([]string, 0, len(m.masters))
	for alias := range m.masters {
		aliases = append(aliases, alias)
	}
	m.masters = make(map[string]masterState)
	m.mu.Unlock()

	for _, alias := range aliases {
		_ = m.Close(alias)
	}
	_ = os.RemoveAll(m.dir)
}

// HasMaster reports whether this process has tracked a master for alias.
func (m *Manager) HasMaster(alias string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.masters[alias]
	return ok
}

// ErrNoMaster indicates that the SFTP session cannot be opened because the
// master connection is not alive.
var ErrNoMaster = errors.New("ssh master connection is not available")
