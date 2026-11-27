package launcher

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"sshtui/internal/appconfig"
)

// Launcher builds the system ssh command used for an interactive terminal.
type Launcher struct {
	sshBinary string
	sshConfig string
	useConfig bool
	extraArgs []string
}

// New creates a launcher and verifies that the ssh binary exists.
func New(cfg appconfig.Config) (*Launcher, error) {
	binary := cfg.SSHBinary
	if binary == "" {
		binary = "ssh"
	}
	if _, err := exec.LookPath(binary); err != nil {
		return nil, fmt.Errorf("find ssh binary %q: %w", binary, err)
	}
	return &Launcher{
		sshBinary: binary,
		sshConfig: cfg.SSHConfig,
		useConfig: cfg.SSHConfigExplicit,
		extraArgs: append([]string(nil), cfg.ExtraArgs...),
	}, nil
}

// Command builds `ssh [options] <alias>` without a shell.
func (l *Launcher) Command(alias string) (*exec.Cmd, error) {
	if err := validateAlias(alias); err != nil {
		return nil, err
	}
	args := make([]string, 0, len(l.extraArgs)+3)
	if l.useConfig && l.sshConfig != "" {
		args = append(args, "-F", l.sshConfig)
	}
	args = append(args, l.extraArgs...)
	args = append(args, alias)
	return exec.Command(l.sshBinary, args...), nil
}

func validateAlias(alias string) error {
	if strings.TrimSpace(alias) == "" {
		return errors.New("empty host alias")
	}
	if strings.HasPrefix(alias, "-") {
		return fmt.Errorf("host alias %q starts with '-'", alias)
	}
	if strings.IndexFunc(alias, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\r' || r == '\n' || r < 0x20 || r == 0x7f
	}) >= 0 {
		return fmt.Errorf("host alias %q contains whitespace or control characters", alias)
	}
	return nil
}

// ExitCode extracts a useful exit code from an ExecProcess error.
func ExitCode(err error) (int, bool) {
	if err == nil {
		return 0, true
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), true
	}
	return -1, false
}
