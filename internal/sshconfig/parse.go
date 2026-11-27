package sshconfig

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const maxIncludeDepth = 16

// Loader reads and resolves an OpenSSH user configuration.
type Loader struct {
	// Path is the root ssh_config file. Empty means ~/.ssh/config.
	Path string
	// SSHConfigDir is the base for relative Include patterns. Empty means
	// ~/.ssh, matching OpenSSH's user-config semantics.
	SSHConfigDir string
	// Home is used for ~ expansion and the default ssh_config location.
	Home string
}

type block struct {
	patterns   []string
	directives []directive
	sourceFile string
	sourceLine int
	implicit   bool
	isMatch    bool
}

type directive struct {
	key   string
	value string
	line  int
}

type parser struct {
	loader   Loader
	blocks   []block
	warnings []Warning
	stack    map[string]bool
}

// Load parses the configuration and resolves effective values for every
// literal host alias.
func (l Loader) Load() (Result, error) {
	home, err := resolveHome(l.Home)
	if err != nil {
		return Result{}, err
	}
	l.Home = home
	if l.Path == "" {
		l.Path = filepath.Join(home, ".ssh", "config")
	} else {
		l.Path = expandHome(l.Path, home)
	}
	if l.SSHConfigDir == "" {
		l.SSHConfigDir = filepath.Join(home, ".ssh")
	}

	p := &parser{
		loader: l,
		stack:  make(map[string]bool),
	}

	blocks, err := p.parseFile(l.Path, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			p.warnings = append(p.warnings, Warning{
				File:    l.Path,
				Message: "ssh config not found",
			})
			return Result{Warnings: p.warnings}, nil
		}
		return Result{}, err
	}
	p.blocks = blocks

	resolved, warnings := resolve(p.blocks)
	p.warnings = append(p.warnings, warnings...)
	return Result{Hosts: resolved, Warnings: p.warnings}, nil
}

func resolveHome(home string) (string, error) {
	if home != "" {
		return home, nil
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	if h == "" {
		return "", errors.New("resolve home directory: empty path")
	}
	return h, nil
}

func expandHome(path, home string) string {
	path = strings.TrimSpace(path)
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:])
	}
	return path
}

func (p *parser) parseFile(path string, depth int) ([]block, error) {
	if depth > maxIncludeDepth {
		p.warn(path, 0, "Include depth exceeded; file ignored")
		return nil, nil
	}

	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	if p.stack[abs] {
		p.warn(path, 0, "Include cycle detected; file ignored")
		return nil, nil
	}
	p.stack[abs] = true
	defer delete(p.stack, abs)

	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var blocks []block
	current := -1
	scanner := bufio.NewScanner(f)
	// Allow long ProxyCommand/IdentityFile lines.
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)

	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if lineNo == 1 {
			line = strings.TrimPrefix(line, "\ufeff")
		}
		key, value, ok := parseLine(line)
		if !ok {
			continue
		}

		switch strings.ToLower(key) {
		case "host":
			patterns := splitFields(value)
			if len(patterns) == 0 {
				p.warn(path, lineNo, "Host without patterns")
				continue
			}
			blocks = append(blocks, block{
				patterns:   patterns,
				sourceFile: path,
				sourceLine: lineNo,
			})
			current = len(blocks) - 1
		case "match":
			blocks = append(blocks, block{
				patterns:   splitFields(value),
				sourceFile: path,
				sourceLine: lineNo,
				isMatch:    true,
			})
			current = len(blocks) - 1
			p.warn(path, lineNo, "Match blocks are not supported and will be ignored")
		case "include":
			included := p.parseInclude(value, path, lineNo, depth)
			blocks = append(blocks, included...)
		default:
			if current < 0 {
				blocks = append(blocks, block{
					patterns:   []string{"*"},
					sourceFile: path,
					sourceLine: lineNo,
					implicit:   true,
				})
				current = len(blocks) - 1
			}
			blocks[current].directives = append(blocks[current].directives, directive{
				key:   key,
				value: unquote(value),
				line:  lineNo,
			})
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return blocks, nil
}

func (p *parser) parseInclude(value, sourceFile string, sourceLine, depth int) []block {
	var out []block
	for _, raw := range splitFields(value) {
		pattern := expandHome(raw, p.loader.Home)
		if !filepath.IsAbs(pattern) {
			pattern = filepath.Join(p.loader.SSHConfigDir, pattern)
		}
		matches, err := filepath.Glob(pattern)
		if err != nil {
			p.warn(sourceFile, sourceLine, fmt.Sprintf("invalid Include pattern %q: %v", raw, err))
			continue
		}
		sort.Strings(matches)
		for _, match := range matches {
			info, statErr := os.Stat(match)
			if statErr != nil {
				p.warn(sourceFile, sourceLine, fmt.Sprintf("include %s: %v", match, statErr))
				continue
			}
			if info.IsDir() {
				continue
			}
			blocks, err := p.parseFile(match, depth+1)
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				p.warn(sourceFile, sourceLine, fmt.Sprintf("include %s: %v", match, err))
				continue
			}
			out = append(out, blocks...)
		}
	}
	return out
}

func (p *parser) warn(file string, line int, message string) {
	p.warnings = append(p.warnings, Warning{
		File:    file,
		Line:    line,
		Message: message,
	})
}

// parseLine splits one logical line into a keyword and a value. Comments
// outside double quotes are stripped.
func parseLine(raw string) (key, value string, ok bool) {
	line := strings.TrimSpace(stripComment(raw))
	if line == "" {
		return "", "", false
	}

	inQuote := false
	escaped := false
	split := -1
	for i, r := range line {
		if escaped {
			escaped = false
			continue
		}
		if r == '\\' && inQuote {
			escaped = true
			continue
		}
		if r == '"' {
			inQuote = !inQuote
			continue
		}
		if !inQuote && (r == '=' || r == ' ' || r == '\t') {
			split = i
			break
		}
	}
	if split < 0 {
		return strings.TrimSpace(line), "", true
	}

	key = strings.TrimSpace(line[:split])
	rest := strings.TrimSpace(line[split:])
	rest = strings.TrimPrefix(rest, "=")
	value = strings.TrimSpace(rest)
	return key, value, true
}

func stripComment(line string) string {
	inQuote := false
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inQuote {
			escaped = true
			continue
		}
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if c == '#' && !inQuote {
			return line[:i]
		}
	}
	return line
}

// splitFields splits a shell-like config value, preserving spaces inside
// double quotes. It does not perform shell expansion.
func splitFields(value string) []string {
	var fields []string
	var b strings.Builder
	inQuote := false
	escaped := false
	flush := func() {
		if b.Len() > 0 {
			fields = append(fields, b.String())
			b.Reset()
		}
	}
	for _, r := range value {
		if escaped {
			b.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' && inQuote {
			escaped = true
			continue
		}
		if r == '"' {
			inQuote = !inQuote
			continue
		}
		if !inQuote && (r == ' ' || r == '\t') {
			flush()
			continue
		}
		b.WriteRune(r)
	}
	flush()
	return fields
}

func unquote(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		value = value[1 : len(value)-1]
	}
	value = strings.ReplaceAll(value, `\"`, `"`)
	value = strings.ReplaceAll(value, `\\`, `\`)
	return value
}
