package sshconfig

// Warning is a non-fatal configuration problem.
type Warning struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Message string `json:"message"`
}

// ResolvedHost is one literal host alias after applying effective SSH options.
type ResolvedHost struct {
	Alias         string   `json:"alias"`
	HostName      string   `json:"hostName"`
	User          string   `json:"user"`
	Port          int      `json:"port"`
	IdentityFiles []string `json:"identityFiles,omitempty"`
	ProxyJump     string   `json:"proxyJump,omitempty"`
	ProxyCommand  string   `json:"proxyCommand,omitempty"`
	Unsupported   string   `json:"unsupported,omitempty"`
	SourceFile    string   `json:"sourceFile"`
	SourceLine    int      `json:"sourceLine"`
}

// Result is the parsed and resolved SSH configuration.
type Result struct {
	Hosts    []ResolvedHost `json:"hosts"`
	Warnings []Warning      `json:"warnings"`
}
