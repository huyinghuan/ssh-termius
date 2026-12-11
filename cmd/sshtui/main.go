package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"text/tabwriter"

	tea "charm.land/bubbletea/v2"

	"sshtui/internal/appconfig"
	"sshtui/internal/host"
	"sshtui/internal/launcher"
	"sshtui/internal/sshconfig"
	"sshtui/internal/ui"
)

var version = "0.1.0"

type options struct {
	configPath string
	sshConfig  string
	all        bool
	list       bool
	json       bool
	noMouse    bool
	version    bool
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	opts, err := parseFlags(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(os.Stderr, "sshtui:", err)
		return 2
	}
	if opts.version {
		fmt.Println("sshtui", version)
		return 0
	}

	cfg, err := appconfig.Load(opts.configPath, opts.sshConfig)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sshtui:", err)
		return 1
	}
	if opts.noMouse {
		cfg.Mouse = false
	}

	loader := sshconfig.Loader{
		Path:         cfg.SSHConfig,
		SSHConfigDir: cfg.SSHConfigDir,
	}

	if opts.list || opts.json {
		return runList(cfg, loader, opts)
	}

	l, err := launcher.New(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sshtui:", err)
		return 1
	}

	model := ui.New(cfg, loader, l, opts.all)
	program := tea.NewProgram(model)
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGHUP, syscall.SIGTERM)
	stopSig := make(chan struct{})
	go func() {
		select {
		case <-sigCh:
			program.Quit()
		case <-stopSig:
		}
	}()
	final, err := program.Run()
	signal.Stop(sigCh)
	close(stopSig)
	switch fm := final.(type) {
	case ui.Model:
		fm.Close()
	case *ui.Model:
		fm.Close()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "sshtui:", err)
		return 1
	}
	return 0
}

func parseFlags(args []string) (options, error) {
	var opts options
	fs := flag.NewFlagSet("sshtui", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), `sshtui - a terminal SSH host picker

Usage:
  sshtui [flags]

Flags:`)
		fs.PrintDefaults()
		fmt.Fprintln(fs.Output(), `
Examples:
  sshtui
  sshtui --all
  sshtui --ssh-config ~/.ssh/config
  sshtui --list
  sshtui --list --json`)
	}

	fs.StringVar(&opts.configPath, "config", "", "application config file (default ~/.config/sshtui/config.toml)")
	fs.StringVar(&opts.sshConfig, "ssh-config", "", "ssh config file (default ~/.ssh/config)")
	fs.BoolVar(&opts.all, "all", false, "start with git-like hosts expanded")
	fs.BoolVar(&opts.list, "list", false, "print parsed hosts and exit")
	fs.BoolVar(&opts.json, "json", false, "print parsed hosts as JSON (implies --list)")
	fs.BoolVar(&opts.noMouse, "no-mouse", false, "disable mouse handling")
	fs.BoolVar(&opts.version, "version", false, "print version and exit")

	if err := fs.Parse(args); err != nil {
		return options{}, err
	}
	if fs.NArg() > 0 {
		return options{}, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if opts.json {
		opts.list = true
	}
	return opts, nil
}

type listHost struct {
	Alias         string   `json:"alias"`
	HostName      string   `json:"hostName"`
	User          string   `json:"user"`
	Port          int      `json:"port"`
	IdentityFiles []string `json:"identityFiles,omitempty"`
	ProxyJump     string   `json:"proxyJump,omitempty"`
	SourceFile    string   `json:"sourceFile"`
	SourceLine    int      `json:"sourceLine"`
	HiddenBy      string   `json:"hiddenBy,omitempty"`
	Unsupported   string   `json:"unsupported,omitempty"`
	Status        string   `json:"status"`
}

type listOutput struct {
	Hosts    []listHost          `json:"hosts"`
	Warnings []sshconfig.Warning `json:"warnings"`
}

func runList(cfg appconfig.Config, loader sshconfig.Loader, opts options) int {
	result, err := loader.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "sshtui:", err)
		return 1
	}

	entries := host.Build(result.Hosts)
	entries = host.Apply(entries, host.Rules{
		HideGitLike: cfg.Filter.HideGitLike,
		HideUserGit: cfg.Filter.HideUserGit,
		GitDomains:  cfg.Filter.GitDomains,
		ForceShow:   cfg.Filter.ForceShow,
		ForceHide:   cfg.Filter.ForceHide,
	})
	entries = host.Sort(entries, cfg.Sort)

	output := make([]listHost, 0, len(entries))
	for _, e := range entries {
		status := "ok"
		switch {
		case e.Unsupported != "":
			status = "unsupported:" + e.Unsupported
		case e.HiddenBy != "":
			status = "hidden:" + e.HiddenBy
		}
		output = append(output, listHost{
			Alias:         e.Alias,
			HostName:      e.HostName,
			User:          e.User,
			Port:          e.Port,
			IdentityFiles: e.IdentityFiles,
			ProxyJump:     e.ProxyJump,
			SourceFile:    e.SourceFile,
			SourceLine:    e.SourceLine,
			HiddenBy:      e.HiddenBy,
			Unsupported:   e.Unsupported,
			Status:        status,
		})
	}

	if opts.json {
		warnings := result.Warnings
		if warnings == nil {
			warnings = []sshconfig.Warning{}
		}
		data, err := json.MarshalIndent(listOutput{
			Hosts:    output,
			Warnings: warnings,
		}, "", "  ")
		if err != nil {
			fmt.Fprintln(os.Stderr, "sshtui:", err)
			return 1
		}
		fmt.Println(string(data))
		return 0
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ALIAS\tHOST\tUSER\tPORT\tSTATUS")
	for _, e := range output {
		fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\n", e.Alias, e.HostName, e.User, e.Port, e.Status)
	}
	if err := w.Flush(); err != nil {
		fmt.Fprintln(os.Stderr, "sshtui:", err)
		return 1
	}

	for _, warning := range result.Warnings {
		if warning.Line > 0 {
			fmt.Fprintf(os.Stderr, "warning: %s:%d: %s\n", warning.File, warning.Line, warning.Message)
		} else {
			fmt.Fprintf(os.Stderr, "warning: %s: %s\n", warning.File, warning.Message)
		}
	}
	return 0
}
