package appconfig

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// FileName is the default application configuration file name.
const FileName = "config.toml"

// Config is the application-level configuration.
type Config struct {
	SSHConfig string   `toml:"ssh_config"`
	SSHBinary string   `toml:"ssh_binary"`
	Sort      string   `toml:"sort"`
	ExtraArgs []string `toml:"extra_args"`

	ReturnAfterConnect bool `toml:"return_after_connect"`

	Filter FilterConfig `toml:"filter"`
	SFTP   SFTPConfig   `toml:"sftp"`

	// Derived, not decoded from TOML.
	SSHConfigExplicit bool   `toml:"-"`
	SSHConfigDir      string `toml:"-"`
	ConfigFileUsed    string `toml:"-"`
}

// FilterConfig controls which hosts are hidden in the host list.
type FilterConfig struct {
	HideGitLike bool     `toml:"hide_git_like"`
	HideUserGit bool     `toml:"hide_user_git"`
	GitDomains  []string `toml:"git_domains"`
	ForceShow   []string `toml:"force_show"`
	ForceHide   []string `toml:"force_hide"`
}

// SFTPConfig controls the file browser, transfers and SSH session lifetime.
type SFTPConfig struct {
	Enabled         bool   `toml:"enabled"`
	LocalStart      string `toml:"local_start"`
	TransferWorkers int    `toml:"transfer_workers"`
	Conflict        string `toml:"conflict"`
	ShowHidden      bool   `toml:"show_hidden"`
	Atomic          bool   `toml:"atomic"`
	ControlPersist  string `toml:"control_persist"`
}

// DefaultFilterDomains is the built-in list of code-hosting domains.
var DefaultFilterDomains = []string{
	"github.com",
	"gitlab.com",
	"bitbucket.org",
	"gitee.com",
	"codeberg.org",
	"ssh.dev.azure.com",
	"vs-ssh.visualstudio.com",
}

// Defaults returns the built-in configuration for the given home directory.
func Defaults(home string) Config {
	sshConfig := filepath.Join(home, ".ssh", "config")
	return Config{
		SSHConfig:          sshConfig,
		SSHBinary:          "ssh",
		Sort:               "config",
		ReturnAfterConnect: true,
		Filter: FilterConfig{
			HideGitLike: true,
			HideUserGit: true,
			GitDomains:  append([]string(nil), DefaultFilterDomains...),
		},
		SFTP: SFTPConfig{
			Enabled:         true,
			LocalStart:      "cwd",
			TransferWorkers: 2,
			Conflict:        "ask",
			Atomic:          true,
			ControlPersist:  "10m",
		},
		SSHConfigDir: filepath.Join(home, ".ssh"),
	}
}

// Load reads the application configuration.
//
// configPath is the --config flag. If empty, the XDG/default path is used and
// a missing file is not an error.
//
// sshConfigOverride is the --ssh-config flag. It takes precedence over the
// configuration file.
func Load(configPath, sshConfigOverride string) (Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Config{}, fmt.Errorf("resolve home directory: %w", err)
	}
	if home == "" {
		return Config{}, errors.New("resolve home directory: empty path")
	}

	cfg := Defaults(home)
	explicitConfig := configPath != ""

	if configPath == "" {
		configPath = DefaultConfigPath(home)
	}
	configPath = ExpandHome(configPath, home)

	if err := readConfigFile(configPath, &cfg); err != nil {
		if !errors.Is(err, os.ErrNotExist) || explicitConfig {
			return Config{}, err
		}
	} else {
		cfg.ConfigFileUsed = configPath
	}

	cfg.SSHConfigDir = filepath.Join(home, ".ssh")
	cfg.SSHConfig = strings.TrimSpace(cfg.SSHConfig)
	if cfg.SSHConfig == "" {
		cfg.SSHConfig = filepath.Join(home, ".ssh", "config")
	}
	cfg.SSHConfig = filepath.Clean(ExpandHome(cfg.SSHConfig, home))

	defaultSSHConfig := filepath.Clean(filepath.Join(home, ".ssh", "config"))
	if sshConfigOverride != "" {
		cfg.SSHConfig = filepath.Clean(ExpandHome(sshConfigOverride, home))
		cfg.SSHConfigExplicit = true
	} else if cfg.SSHConfig != defaultSSHConfig {
		cfg.SSHConfigExplicit = true
	}

	if cfg.SSHBinary == "" {
		cfg.SSHBinary = "ssh"
	}
	if cfg.Sort != "config" && cfg.Sort != "alpha" {
		cfg.Sort = "config"
	}
	if cfg.SFTP.TransferWorkers < 1 {
		cfg.SFTP.TransferWorkers = 1
	}
	if cfg.SFTP.TransferWorkers > 4 {
		cfg.SFTP.TransferWorkers = 4
	}
	cfg.SFTP.Conflict = strings.TrimSpace(cfg.SFTP.Conflict)
	if cfg.SFTP.Conflict == "" {
		cfg.SFTP.Conflict = "ask"
	}
	switch cfg.SFTP.Conflict {
	case "ask", "overwrite", "skip", "rename":
	default:
		return Config{}, fmt.Errorf("invalid sftp.conflict %q (want ask, overwrite, skip, or rename)", cfg.SFTP.Conflict)
	}
	cfg.SFTP.ControlPersist = strings.TrimSpace(cfg.SFTP.ControlPersist)
	if cfg.SFTP.ControlPersist == "" {
		cfg.SFTP.ControlPersist = "10m"
	}
	if !ValidControlPersist(cfg.SFTP.ControlPersist) {
		return Config{}, fmt.Errorf("invalid sftp.control_persist %q (want yes or a positive OpenSSH duration such as 10m)", cfg.SFTP.ControlPersist)
	}

	return cfg, nil
}

// ValidControlPersist reports whether v is a safe OpenSSH ControlPersist value
// that keeps a ControlMaster alive ("yes" or a positive duration like "10m",
// "600", or "1h30m").
func ValidControlPersist(v string) bool {
	v = strings.TrimSpace(v)
	if v == "" {
		return false
	}
	if strings.EqualFold(v, "yes") {
		return true
	}
	// Parse one or more <digits>[s|m|h|d|w] segments (OpenSSH convtime format).
	var total uint64
	i := 0
	for i < len(v) {
		start := i
		for i < len(v) && v[i] >= '0' && v[i] <= '9' {
			i++
		}
		if i == start {
			return false
		}
		var n uint64
		for _, c := range v[start:i] {
			n = n*10 + uint64(c-'0')
			if n > 1<<32 {
				n = 1 << 32
			}
		}
		var mult uint64 = 1
		if i < len(v) {
			switch v[i] {
			case 's', 'S':
				mult = 1
			case 'm', 'M':
				mult = 60
			case 'h', 'H':
				mult = 3600
			case 'd', 'D':
				mult = 86400
			case 'w', 'W':
				mult = 604800
			default:
				return false
			}
			i++
		}
		total += n * mult
	}
	return total > 0
}

// DefaultConfigPath returns the default per-user configuration path.
func DefaultConfigPath(home string) string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "sshtui", FileName)
	}
	return filepath.Join(home, ".config", "sshtui", FileName)
}

func readConfigFile(path string, cfg *Config) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	dec := toml.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(cfg); err != nil {
		if unknown, ok := errors.AsType[*toml.StrictMissingError](err); ok {
			keys := make([]string, len(unknown.Errors))
			for i, field := range unknown.Errors {
				keys[i] = fmt.Sprintf("%q", strings.Join(field.Key(), "."))
			}
			return fmt.Errorf("parse %s: unknown configuration keys: %s", path, strings.Join(keys, ", "))
		}
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}

// ExpandHome expands a leading ~ or ~/ using home.
func ExpandHome(path, home string) string {
	path = strings.TrimSpace(path)
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:])
	}
	return path
}
