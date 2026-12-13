# ssh-termius

[Latest release](https://github.com/huyinghuan/ssh-termius/releases/latest) · [GitHub Packages](https://github.com/huyinghuan/ssh-termius/pkgs/npm/ssh-termius) · [MIT license](LICENSE)

A terminal SSH host picker and two-endpoint SFTP browser inspired by Termius.
It reads your OpenSSH config, shows hosts as grouped cards, and hands the
terminal over to native `ssh` for interactive sessions. SFTP runs in the TUI,
with OpenSSH handling authentication and `pkg/sftp` handling file operations.

> **P0 complete** — host cards, terminal connections, SFTP endpoint selection,
> copy transfers, queue/progress, conflict handling, and new-folder creation are
> implemented. Delete/rename and the P1 roadmap are not.

## Contents

- [Install](#install)
- [Quick start](#quick-start)
- [Hosts](#hosts)
- [SFTP](#sftp)
- [Keys](#keys)
- [Configuration](#configuration)
- [Architecture](#architecture)
- [Development](#development)
- [Releasing](#releasing)
- [Security](#security)
- [Limitations](#limitations)
- [License](#license)

## Install

### Download a binary from GitHub Releases

Choose your platform below or browse [all releases](https://github.com/huyinghuan/ssh-termius/releases).
These downloads work without a GitHub account, Node.js or Go. You need OpenSSH
to connect to hosts. Run `uname -m` to check your CPU architecture.

| Platform | Apple Silicon / ARM64 (`arm64`, `aarch64`) | Intel / AMD (`x86_64`) |
|---|---|---|
| macOS | [sshtui-darwin-arm64](https://github.com/huyinghuan/ssh-termius/releases/latest/download/sshtui-darwin-arm64) | [sshtui-darwin-amd64](https://github.com/huyinghuan/ssh-termius/releases/latest/download/sshtui-darwin-amd64) |
| Linux | [sshtui-linux-arm64](https://github.com/huyinghuan/ssh-termius/releases/latest/download/sshtui-linux-arm64) | [sshtui-linux-amd64](https://github.com/huyinghuan/ssh-termius/releases/latest/download/sshtui-linux-amd64) |

Download [checksums.txt](https://github.com/huyinghuan/ssh-termius/releases/latest/download/checksums.txt)
from the same release. In the download directory, set `file` to the binary
you chose and verify its SHA-256 checksum before installing.

```bash
file=sshtui-darwin-arm64
grep "  $file$" checksums.txt | shasum -a 256 -c - &&
  mkdir -p "$HOME/.local/bin" &&
  install -m 755 "$file" "$HOME/.local/bin/sshtui"
"$HOME/.local/bin/sshtui" --version
```

On Linux, you can use `sha256sum -c -` in place of `shasum -a 256 -c -`.
Add `$HOME/.local/bin` to your `PATH` to run `sshtui` from any directory.

### Install with npm from GitHub Packages

`@huyinghuan/ssh-termius` includes prebuilt binaries for macOS and Linux on
`arm64` and `x64`. You need Node.js 18+ for the launcher and OpenSSH for
connections. The installed command is `sshtui`.

**Why sign in for a public package?** Anyone can view this package on GitHub.
GitHub's npm registry [requires authentication even for public downloads](https://docs.github.com/en/packages/learn-github-packages/about-permissions-for-github-packages#visibility-and-access-permissions-for-packages).
If npm already uses `https://npm.pkg.github.com` for `@huyinghuan` and has
a valid token, skip to the install command.

**First-time setup** — Create a GitHub
[personal access token (classic)](https://github.com/settings/tokens)
with `read:packages`. Enter your GitHub username and paste the token at the
password prompt.

```bash
npm login --scope=@huyinghuan --registry=https://npm.pkg.github.com --auth-type=legacy
```

This routes the `@huyinghuan` scope to GitHub Packages and leaves your default
npm registry unchanged.

**Install and run**

```bash
npm install -g @huyinghuan/ssh-termius
sshtui --version
sshtui
```

**Run without a global install**

```bash
npx --package=@huyinghuan/ssh-termius sshtui
```

To update, run `npm install -g @huyinghuan/ssh-termius@latest`.
For an installation without GitHub authentication, [download a binary](#download-a-binary-from-github-releases).

### Build from source

Requirements: Go 1.26+, OpenSSH, macOS or Linux.

```bash
go install ./cmd/sshtui
# or
make build
./bin/sshtui
```

To build the npm package locally:

```bash
npm run build:npm
node npm/launcher.js
```

## Quick start

```bash
sshtui
```

1. Choose a host from the **Hosts** tab.
2. Press `Enter` to open a native ssh session.
3. Switch to the **SFTP** tab with `Tab`, then choose the left and right
   endpoints independently.
4. Press `c` to copy the active side's selection to the other side.

Opening SFTP never connects automatically. The host selected in Hosts is only a
highlighted suggestion in the left picker.

## Hosts

- Reads `~/.ssh/config` and follows `Include` (globs, `~`, recursion, cycle
  detection).
- Shows literal host aliases with effective hostname, user, port, identity
  files, and `ProxyJump`.
- Cards are grouped by source config file name:
  - `~/.ssh/config` → `config`
  - `~/.ssh/config.d/work` → `work`
  - same file name from different paths → one group
- Group headers are simple horizontal rules; group order follows first
  appearance.
- Cards show alias, IP/hostname, user, and status badges.
- Multiple cards per row; responsive 2–4 columns depending on terminal width.
- Search across alias, hostname, and user.
- Git-like hosts (GitHub/GitLab/etc.) are hidden automatically; press `a` to
  reveal them.
- Hosts using `ProxyCommand` are excluded; only common OpenSSH configurations
  are supported. `ProxyJump` is supported.
- Read-only SSH config; no keys or passwords are read.

## SFTP

- The SFTP tab is a workspace with **two independent endpoints**.
- Each side can be:
  - the local filesystem
  - any SSH host from the config
- Two distinct remote hosts are allowed; each gets its own OpenSSH
  ControlMaster and SFTP session.
- Selecting an endpoint is explicit: `Enter` confirms it. No connection happens
  merely by opening the SFTP tab.
- Fast connection failures stay in the SFTP error view. Press:
  - `a`/`Enter` to run interactive ssh authentication in the terminal
    (password, OTP, host key)
  - `r` to retry the fast path
  - `o` or `Esc` to choose the endpoint again
- Native ssh handles agent, host keys, ProxyJump, and 2FA.
- Dual-pane file browser at 80+ columns; single-pane fallback below 80.
- Path jump (`Ctrl+L`), per-pane filter, dotfile toggle, refresh.
- Multi-select with `Space`; copy files/directories recursively with `c`.
- Transfer queue with progress, speed, ETA, cancellation, and background
  execution while switching tabs.
- Conflict policies: ask, overwrite, skip, automatic rename.
- New-folder creation in either pane.
- Atomic writes (temporary file + rename); symlinks and special files are
  skipped.
- `Ctrl+W` closes both sides; `q` returns to Hosts and keeps the sides in the
  background.

## Keys

The TUI uses keyboard controls only.

### Global

| Key | Action |
|---|---|
| `Tab` / `Shift+Tab` | Next / previous top tab |
| `Ctrl+Tab` / `Ctrl+Shift+Tab` | Alias for top-tab switching |
| `1` / `2` / `3` | Hosts / SFTP / Transfers |
| `Ctrl+C` | Quit |

### Hosts

| Key | Action |
|---|---|
| `←/→`, `h/l` | Move one card |
| `↑/↓`, `j/k` | Move one card row |
| `Home/End`, `g/G` | Top / bottom |
| `PgUp/PgDn` | Page |
| `/` | Search |
| `Enter` | Connect terminal |
| `a` | Show/hide git-like hosts |
| `r` | Reload ssh config |
| `w` | Show parse warnings |
| `q` | Quit (confirms if SFTP is open) |

### SFTP

| Key | Action |
|---|---|
| `←/→` / `Ctrl+O` | Switch active side |
| `↑/↓`, `j/k` | Move; in a host picker, choose a host |
| `PgUp/PgDn` | Page |
| `Home/End`, `g/G` | Top / bottom |
| `Enter` | Choose endpoint / enter directory |
| `Backspace` / `Ctrl+H` | Parent directory |
| `Space` | Toggle selection |
| `Ctrl+A` | Select all visible entries |
| `c` | Copy selection to the other side |
| `a` | Authenticate the failed active side in the terminal |
| `o` | Re-choose the host for the active side |
| `n` | New folder |
| `/` | Filter current pane |
| `h` | Show/hide dotfiles |
| `r` | Refresh / retry |
| `Ctrl+L` | Go to path |
| `t` / `3` | Open transfer queue |
| `Ctrl+W` | Close both sides (confirms if transfers active) |
| `Esc` | Disconnect/reset the active side to its host picker |
| `q` | Back to Hosts; sides stay in the background |
| `w` | Parse warnings |

### Transfers

| Key | Action |
|---|---|
| `↑/↓`, `j/k` | Select job |
| `PgUp/PgDn` | Page |
| `Home/End`, `g/G` | Top / bottom |
| `c` | Cancel selected job |
| `C` | Cancel all jobs |
| `1` / `q` / `Esc` | Back to Hosts |

## Configuration

The app config is optional. Default path:

```text
~/.config/sshtui/config.toml
```

Example:

```toml
ssh_config = "~/.ssh/config"
ssh_binary = "ssh"
sort = "config"                    # config | alpha
return_after_connect = true
extra_args = []                    # e.g. ["-o", "ServerAliveInterval=30"]

[filter]
hide_git_like = true
hide_user_git = true
git_domains = [
  "github.com",
  "gitlab.com",
  "bitbucket.org",
  "gitee.com",
  "codeberg.org",
  "ssh.dev.azure.com",
  "vs-ssh.visualstudio.com",
]
force_show = []
force_hide = []

[sftp]
enabled = true
local_start = "cwd"                # cwd | home | absolute path | ~/path
transfer_workers = 2               # 1-4
conflict = "ask"                   # ask | overwrite | skip | rename
show_hidden = false
atomic = true                      # false allows direct writes to new local files
control_persist = "10m"            # master crash fallback
```

`force_show` / `force_hide` match the alias or hostname and support `*` / `?`.
`conflict = "rename"` means automatic conflict resolution, not a manual rename
command.

Uploads and overwrites always use a temporary file, even with `atomic = false`.
The transfer checks the file type and size before renaming it. If a server
cannot replace an existing file with a single rename, the transfer fails
and keeps the original. Choose auto-rename to save a separate copy.

Canceling a stalled transfer lets the queue advance after a short grace
period. A rename already sent to the server may still complete. If a write
to the same path is pending, wait for it to finish before retrying. Closing
the SFTP session interrupts outstanding requests. A lost connection can
leave a `.sshtui-*.part` file on the server.

## Architecture

The system design is in [`docs/system-design.md`](docs/system-design.md).

```text
Hosts tab ── Enter ── tea.ExecProcess(ssh alias)

SFTP tab
  ├─ Left endpoint picker ── Local filesystem or SSH host ── pane A
  └─ Right endpoint picker ─ Local filesystem or SSH host ── pane B
                         │
                         └─ OpenSSH ControlMaster per remote
                              └─ pkg/sftp.Client per remote
                                   └─ Active side --c--> other side
                                        └─ Transfers tab
```

- Terminal mode delegates the whole tty to native `ssh`.
- SFTP uses `tea.ExecProcess` only for explicit interactive authentication.
- The SFTP workspace and transfers are application-level state; switching tabs
  does not cancel them.
- `ProxyCommand` hosts are marked unsupported during resolution and never enter
  the connectable list.
- No shell command construction for local or remote paths; file operations use
  APIs.

## Development

```bash
go test ./...
go test -race ./...
go vet ./...
make build
```

Optional local-sshd integration tests:

```bash
SSHTUI_TEST_SSH_CONFIG=/path/to/ssh_config \
SSHTUI_TEST_SSH_ALIAS=test-host \
go test ./internal/sftpsession ./internal/transfer -run Integration -v
```

The suite covers SSH config parsing, Include/first-match semantics, host
filtering, command construction, card/group layout, core TUI behavior, SFTP
endpoint state, transfer planning/conflicts/atomic writes, and local-sshd SFTP
integration.

### npm package layout

```text
package.json          # npm metadata and launcher entry
npm/launcher.js       # selects the platform binary
scripts/build-npm.sh  # cross-compiles macOS/Linux arm64/x64 binaries
dist/                 # generated binaries (ignored by git)
```

`npm pack` runs `prepack` and builds `dist/` automatically.

## Releasing

Pushing a `v*` tag starts the [release workflow](.github/workflows/release.yml).
The tag must match the version in `package.json` and `package-lock.json`.
The workflow runs `go vet`, Go tests with the race detector and `npm test`,
then builds all four binaries once. Two jobs use the same archive.

- **GitHub Releases** uploads the four binaries and `checksums.txt` to a draft
  with `contents: write`, then publishes it. A rerun resumes incomplete uploads
  and refuses to replace published files with different contents.
- **GitHub Packages** publishes the npm archive with `packages: write`.
  A separate job with `packages: read` retries installation from the registry
  and checks `sshtui --version` on Linux.

All jobs use GitHub's built-in token. Use **Re-run failed jobs** to retry
just the failed steps of the release process.

Go embeds the version from `package.json`. To prepare a patch release, run
`npm version patch --no-git-tag-version` and commit both npm manifests.
Then push the branch and matching tag.

```bash
tag="v$(node -p "require('./package.json').version")"
git tag -a "$tag" -m "$tag"
git push origin main
git push origin "$tag"
```

If GitHub skips the tag event during a bulk push, open the
[release workflow](https://github.com/huyinghuan/ssh-termius/actions/workflows/release.yml),
choose **Run workflow** and select the unpublished version tag.

## Security

- Passwords, OTPs, and passphrases are handled by native `ssh`, not this app.
- The app does not read or copy private keys.
- SSH config is read-only.
- Commands are executed with argv, not through a shell.
- Host key verification is left to OpenSSH; strict checking is not disabled.
- ControlMaster socket directories are private (`0700`) and cleaned up on exit.
- File deletion is not exposed in P0; transfer temp files are cleaned up on
  failure/cancel.

## Limitations

- No delete/rename in P0 (P1).
- No pause/resume, retry, or resume-after-interruption for transfers.
- No built-in editor or file previews.
- No Finder drag-and-drop.
- One SFTP workspace with two endpoints; no arbitrary number of session tabs.
- macOS/Linux only; Windows is not supported.
- `ProxyCommand` is intentionally unsupported.

## License

MIT. See [LICENSE](LICENSE).
