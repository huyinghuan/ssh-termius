package host

import (
	"net"
	"sort"
	"strconv"
	"strings"

	"sshtui/internal/sshconfig"
)

// Hidden reasons.
const (
	HiddenGitProvider = "git-provider"
	HiddenGitUser     = "git-user"
	HiddenForced      = "forced"
)

// Entry is a host displayed in the list.
type Entry struct {
	Alias         string
	HostName      string
	User          string
	Port          int
	IdentityFiles []string
	ProxyJump     string
	Unsupported   string
	SourceFile    string
	SourceLine    int
	HiddenBy      string
}

// Rules controls host visibility.
type Rules struct {
	HideGitLike bool
	HideUserGit bool
	GitDomains  []string
	ForceShow   []string
	ForceHide   []string
}

// Build maps resolved SSH hosts into UI entries.
func Build(resolved []sshconfig.ResolvedHost) []Entry {
	out := make([]Entry, 0, len(resolved))
	for _, h := range resolved {
		port := h.Port
		if port == 0 {
			port = 22
		}
		user := h.User
		if user == "" {
			user = "user"
		}
		out = append(out, Entry{
			Alias:         h.Alias,
			HostName:      h.HostName,
			User:          user,
			Port:          port,
			IdentityFiles: append([]string(nil), h.IdentityFiles...),
			ProxyJump:     h.ProxyJump,
			Unsupported:   h.Unsupported,
			SourceFile:    h.SourceFile,
			SourceLine:    h.SourceLine,
		})
	}
	return out
}

// Apply sets HiddenBy for each entry. It does not remove entries; the UI needs
// hidden entries for the "show hidden" mode and for diagnostics.
func Apply(entries []Entry, rules Rules) []Entry {
	out := make([]Entry, len(entries))
	copy(out, entries)
	for i := range out {
		e := &out[i]
		if e.Unsupported != "" {
			e.HiddenBy = ""
			continue
		}
		if matchesAny(rules.ForceShow, *e) {
			e.HiddenBy = ""
			continue
		}
		if matchesAny(rules.ForceHide, *e) {
			e.HiddenBy = HiddenForced
			continue
		}
		if rules.HideGitLike && isGitHost(*e, rules.GitDomains) {
			e.HiddenBy = HiddenGitProvider
			continue
		}
		if rules.HideUserGit && strings.EqualFold(strings.TrimSpace(e.User), "git") {
			e.HiddenBy = HiddenGitUser
			continue
		}
		e.HiddenBy = ""
	}
	return out
}

// IsGitHidden reports whether HiddenBy was produced by the automatic git filter.
func IsGitHidden(hiddenBy string) bool {
	return hiddenBy == HiddenGitProvider || hiddenBy == HiddenGitUser
}

// Visible reports whether an entry should be rendered.
func (e Entry) Visible(showHidden bool) bool {
	if e.Unsupported != "" {
		return false
	}
	if e.HiddenBy == "" {
		return true
	}
	return showHidden && IsGitHidden(e.HiddenBy)
}

// Target returns the host:port label used by the list.
func (e Entry) Target() string {
	host := e.HostName
	if host == "" {
		host = e.Alias
	}
	if e.Port == 0 || e.Port == 22 {
		return host
	}
	return net.JoinHostPort(host, strconv.Itoa(e.Port))
}

func isGitHost(e Entry, domains []string) bool {
	hostname := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(e.HostName)), ".")
	if hostname == "" {
		hostname = strings.ToLower(strings.TrimSpace(e.Alias))
	}
	for _, domain := range domains {
		domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
		if domain == "" {
			continue
		}
		if hostname == domain || strings.HasSuffix(hostname, "."+domain) {
			return true
		}
	}
	return false
}

func matchesAny(patterns []string, e Entry) bool {
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}
		if globMatch(pattern, e.Alias) || globMatch(pattern, e.HostName) {
			return true
		}
	}
	return false
}

func globMatch(pattern, value string) bool {
	if value == "" {
		return false
	}
	p := []rune(strings.ToLower(pattern))
	t := []rune(strings.ToLower(value))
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

// Sort returns entries ordered by the configured mode. Unknown modes fall back
// to config order.
func Sort(entries []Entry, mode string) []Entry {
	out := make([]Entry, len(entries))
	copy(out, entries)
	if mode != "alpha" {
		return out
	}
	sort.SliceStable(out, func(i, j int) bool {
		return strings.ToLower(out[i].Alias) < strings.ToLower(out[j].Alias)
	})
	return out
}

// Counts summarizes the current list.
type Counts struct {
	Total       int
	Visible     int
	GitHidden   int
	Forced      int
	Unsupported int
}

func Count(entries []Entry, showHidden bool) Counts {
	var c Counts
	c.Total = len(entries)
	for _, e := range entries {
		if e.Unsupported != "" {
			c.Unsupported++
			continue
		}
		if e.HiddenBy == HiddenForced {
			c.Forced++
		}
		if IsGitHidden(e.HiddenBy) && !showHidden {
			c.GitHidden++
		}
		if e.Visible(showHidden) {
			c.Visible++
		}
	}
	return c
}
