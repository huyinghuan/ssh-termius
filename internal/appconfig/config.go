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
	Mouse     bool     `toml:"mouse"`
	ExtraArgs []string `toml:"extra_args"`

	ConnectOnSingleClick bool `toml:"connect_on_single_click"`
	ReturnAfterConnect   bool `toml:"return_after_connect"`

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

// SFTPConfig is reserved for the SFTP milestone. It is loaded now so the
// configuration surface stays stable.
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
		Mouse:              true,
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
	cfg.SSHConfig = ExpandHome(cfg.SSHConfig, home)

	if sshConfigOverride != "" {
		cfg.SSHConfig = ExpandHome(sshConfigOverride, home)
		cfg.SSHConfigExplicit = true
	} else if cfg.SSHConfig != filepath.Join(home, ".ssh", "config") {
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
	if cfg.SFTP.Conflict == "" {
		cfg.SFTP.Conflict = "ask"
	}

	return cfg, nil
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

	if err := toml.NewDecoder(f).Decode(cfg); err != nil {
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
