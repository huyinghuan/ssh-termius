package sshconfig

import (
	"fmt"
	"os"
	"os/user"
	"strconv"
	"strings"
)

type candidate struct {
	alias      string
	sourceFile string
	sourceLine int
}

func resolve(blocks []block) ([]ResolvedHost, []Warning) {
	candidates, warnings := extractAliases(blocks)
	out := make([]ResolvedHost, 0, len(candidates))
	defaultUser := currentUser()

	for _, candidate := range candidates {
		host := ResolvedHost{
			Alias:      candidate.alias,
			HostName:   candidate.alias,
			User:       defaultUser,
			Port:       22,
			SourceFile: candidate.sourceFile,
			SourceLine: candidate.sourceLine,
		}

		if value, _, _, ok := firstValue(blocks, candidate.alias, "hostname"); ok {
			if v := strings.TrimSpace(value); v != "" {
				host.HostName = v
			}
		}
		if value, _, _, ok := firstValue(blocks, candidate.alias, "user"); ok {
			if v := strings.TrimSpace(value); v != "" {
				host.User = v
			}
		}
		if value, file, line, ok := firstValue(blocks, candidate.alias, "port"); ok {
			v := strings.TrimSpace(value)
			if v != "" {
				port, err := strconv.Atoi(v)
				if err != nil || port < 1 || port > 65535 {
					warnings = append(warnings, Warning{
						File:    file,
						Line:    line,
						Message: fmt.Sprintf("invalid Port %q for %s; using 22", v, candidate.alias),
					})
				} else {
					host.Port = port
				}
			}
		}
		if value, _, _, ok := firstValue(blocks, candidate.alias, "proxyjump"); ok {
			if v := strings.TrimSpace(value); v != "" && !strings.EqualFold(v, "none") {
				host.ProxyJump = v
			}
		}
		for _, d := range allValues(blocks, candidate.alias, "identityfile") {
			if v := strings.TrimSpace(d.value); v != "" {
				host.IdentityFiles = append(host.IdentityFiles, v)
			}
		}
		if value, file, line, ok := firstValue(blocks, candidate.alias, "proxycommand"); ok {
			v := strings.TrimSpace(value)
			if v != "" && !strings.EqualFold(v, "none") {
				host.ProxyCommand = v
				host.Unsupported = "proxy-command"
				warnings = append(warnings, Warning{
					File:    file,
					Line:    line,
					Message: fmt.Sprintf("skipping %s: ProxyCommand is not supported", candidate.alias),
				})
			}
		}

		out = append(out, host)
	}
	return out, warnings
}

func extractAliases(blocks []block) ([]candidate, []Warning) {
	seen := make(map[string]bool)
	var aliases []candidate
	var warnings []Warning

	for _, b := range blocks {
		if b.isMatch || b.implicit {
			continue
		}
		for _, pattern := range b.patterns {
			pattern = strings.TrimSpace(pattern)
			if !isLiteralPattern(pattern) {
				continue
			}
			if !b.matchesOuter(pattern) {
				continue
			}
			if strings.HasPrefix(pattern, "-") || hasControlChar(pattern) {
				warnings = append(warnings, Warning{
					File:    b.sourceFile,
					Line:    b.sourceLine,
					Message: fmt.Sprintf("invalid host alias %q; skipped", pattern),
				})
				continue
			}
			if strings.ContainsAny(pattern, " \t") {
				warnings = append(warnings, Warning{
					File:    b.sourceFile,
					Line:    b.sourceLine,
					Message: fmt.Sprintf("invalid host alias %q; contains whitespace", pattern),
				})
				continue
			}
			if seen[pattern] {
				continue
			}
			seen[pattern] = true
			aliases = append(aliases, candidate{
				alias:      pattern,
				sourceFile: b.sourceFile,
				sourceLine: b.sourceLine,
			})
		}
	}
	return aliases, warnings
}

func isLiteralPattern(pattern string) bool {
	if pattern == "" || strings.HasPrefix(pattern, "!") {
		return false
	}
	return !strings.ContainsAny(pattern, "*?")
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func (b block) matchesOuter(alias string) bool {
	for _, group := range b.outer {
		if !matchesPatternList(group, alias) {
			return false
		}
	}
	return true
}

func (b block) matches(alias string) bool {
	if !b.matchesOuter(alias) {
		return false
	}
	return matchesPatternList(b.patterns, alias)
}

func matchesPatternList(patterns []string, alias string) bool {
	matched := false
	for _, pattern := range patterns {
		if strings.HasPrefix(pattern, "!") {
			if patternMatch(pattern[1:], alias) {
				return false
			}
			continue
		}
		if patternMatch(pattern, alias) {
			matched = true
		}
	}
	return matched
}

// patternMatch implements OpenSSH wildcard matching where only '*' and '?' are
// wildcards and matching is case-sensitive.
func patternMatch(pattern, s string) bool {
	p := []rune(pattern)
	t := []rune(s)
	pi, ti := 0, 0
	starIdx, matchIdx := -1, 0
	for ti < len(t) {
		if pi < len(p) && (p[pi] == '?' || p[pi] == t[ti]) {
			pi++
			ti++
		} else if pi < len(p) && p[pi] == '*' {
			starIdx = pi
			matchIdx = ti
			pi++
		} else if starIdx != -1 {
			pi = starIdx + 1
			matchIdx++
			ti = matchIdx
		} else {
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}

func firstValue(blocks []block, alias, key string) (value, file string, line int, ok bool) {
	for _, b := range blocks {
		if b.isMatch || !b.matches(alias) {
			continue
		}
		for _, d := range b.directives {
			if strings.EqualFold(d.key, key) {
				return d.value, b.sourceFile, d.line, true
			}
		}
	}
	return "", "", 0, false
}

func allValues(blocks []block, alias, key string) []directive {
	var out []directive
	for _, b := range blocks {
		if b.isMatch || !b.matches(alias) {
			continue
		}
		for _, d := range b.directives {
			if strings.EqualFold(d.key, key) {
				out = append(out, directive{
					key:   d.key,
					value: d.value,
					line:  d.line,
				})
			}
		}
	}
	return out
}

func currentUser() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		name := u.Username
		if i := strings.LastIndexAny(name, `\/`); i >= 0 {
			name = name[i+1:]
		}
		return name
	}
	if v := os.Getenv("USER"); v != "" {
		return v
	}
	if v := os.Getenv("USERNAME"); v != "" {
		return v
	}
	return "user"
}
