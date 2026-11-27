# sshtui 系统设计文档

> 状态：Draft v0.6  
> 日期：2026-11-27  
> 产品形态：终端 TUI  
> 工作名：`sshtui`（可改）  
> 平台：macOS / Linux 优先  
> 导航：顶部 Tab Bar（参考 opencode-cli）  
> 范围调整：不支持 ProxyCommand；P0 SFTP 不做删除/重命名；不支持 Finder 拖拽  
> 实施状态：P0 已完成（M1–M4）；主机卡片分组、SFTP 双端点选择、复制传输、队列、冲突处理、新建目录已落地；删除/重命名为 P1

---

## 0. 文档说明

本文档描述一个“简化版 Termius”终端工具的完整设计，包含两大部分：

1. **Terminal 主机启动器**：读取 `~/.ssh/config`，展示可连接主机，选择后由系统 ssh 接管终端。
2. **可视化 SFTP 文件管理**：左右两个独立端点（本地或远端服务器）的双栏浏览、复制传输、队列、进度和文件操作。

核心架构决策：

- Terminal 模式不实现内嵌终端模拟器，直接把 tty 交给系统 `ssh`。
- SFTP 模式不能交给 `sftp` CLI 解析文本，而是使用 **OpenSSH ControlMaster 负责认证/传输 + `pkg/sftp` 负责 SFTP 协议和文件操作**。
- TUI 只负责选择、展示和编排；密码、OTP、host key、ProxyJump 全部复用原生 OpenSSH。
- 不支持 `ProxyCommand`：解析到有效 `ProxyCommand` 的主机不进入可连接列表，只在警告和 `--list` 中说明。软件只覆盖常规 SSH 配置。
- 应用使用顶部 Tab Bar 作为一级导航：`Hosts`、`SFTP`、`Transfers`。SFTP 从顶部 tab 进入，而不是隐藏在主机的快捷键里。
- 不支持从 Finder 直接拖拽文件到终端；SFTP 使用双栏 + 键盘/鼠标操作。
- 应用不读取、不保存、不复制私钥内容，不保存密码。

---

## 1. 产品定义

### 1.1 一句话定位

运行后自动列出 `~/.ssh/config` 中可交互登录的主机，搜索/选择后用系统 ssh 连接；同时提供类似 Termius 的可视化 SFTP 双栏文件传输。打开 SFTP 不会自动连接主机，用户分别选择左右两侧端点。

### 1.2 核心价值

- 打开终端就能看到主机列表，不用记 alias。
- 键盘优先，支持鼠标点击。
- 自动过滤 GitHub/GitLab 这类给 git 用的 SSH 配置。
- 原生 ssh 认证与代理能力，安全边界清晰。
- 在同一个 TUI 里完成终端连接和文件传输。

### 1.3 目标用户

本机有大量 SSH 配置、经常在多台服务器之间切换、需要在服务器之间复制文件的开发者。

### 1.4 设计原则

1. **Terminal 模式是选择器，不是终端模拟器。** 连接阶段完全交给系统 ssh。
2. **alias 是连接契约。** 展示的 host/user/port 只用于阅读，真正连接永远 `ssh <alias>`。
3. **SFTP 复用 OpenSSH 认证。** Go 侧只处理 SFTP 协议、目录、传输和进度。
4. **配置只读。** P0 不写 `~/.ssh/config`，不读取私钥内容。
5. **过滤是纯函数。** 解析结果 + 过滤规则 → 可见列表，UI 不参与业务判断。
6. **默认零网络探测。** 启动主机列表时不 ping、不探测端口。
7. **所有慢操作异步。** 目录读取、传输、扫描都在后台执行，不阻塞 TUI 事件循环。
8. **安全默认值。** 不放宽 host key 校验，不自动接受未知主机，不把文件名直接输出到终端。

### 1.5 成功标准

- 从启动到完成终端连接不超过 2 次有效操作。
- 100 台主机启动时间 < 200ms。
- 连续连接/断开 10 次，终端不花屏、不残留状态。
- SFTP 上传 100MB 文件进度准确，内存占用稳定。
- 传输中断后不破坏已有目标文件，不残留正式半文件。
- 应用退出后 SFTP 子进程、master、socket、临时文件全部清理。

---

## 2. 需求文档

### 2.1 范围与优先级

| 优先级 | 内容 |
|---|---|
| **P0 / MVP** | 解析 `~/.ssh/config` + `Include`；主机卡片网格；搜索；键盘/鼠标选择；git 类配置过滤；原生 ssh 终端连接；SFTP 左右端点选择；双栏浏览；复制传输；传输队列/进度/取消；冲突处理；新建目录；错误提示 |
| **P1** | 按配置文件分组、标签/收藏、最近连接、详情面板、`$EDITOR` 打开配置、`ssh -G` 精确解析、主题、中文界面；SFTP 删除/重命名、暂停/恢复/重试/续传、权限与 mtime 保留、符号链接、多会话标签、远端到远端复制、内置编辑器 |
| **P2** | 文件预览、校验和、带宽限制、目录同步、Windows 深度适配、云同步 |
| **明确不做** | 内嵌终端模拟器、密码保险库、自动生成密钥、修改/托管远端配置、Telnet/串口、系统级拖拽、云同步 |

> P0 的 `~/.ssh/config` 只读。不提供“在 TUI 里编辑 Host”的功能，避免误改配置。
>
> SFTP 是 P0 能力，但建议分阶段交付，不与 Terminal MVP 一次性混做。

### 2.2 核心用户流程

#### Terminal

```text
运行 sshtui
  → 读取 ~/.ssh/config 和 Include
  → 解析主机、过滤 git 类条目
  → 展示列表（默认选中第一项）
  → 输入关键字过滤 / 方向键移动
  → Enter 或双击
  → TUI 释放终端，系统 ssh 接管
  → 远程执行 exit / 断开
  → TUI 恢复，显示退出码提示
  → 可继续选择其他主机，或 q 退出
```

#### SFTP（顶部 Tab 进入）

```text
任意页面
  → 点击顶部 SFTP tab（或 Tab / Ctrl+Tab 切换）
  → 只打开 SFTP 工作区，不连接任何主机
  → 左侧显示端点选择器：Local 或任意 SSH 主机
  → 右侧显示端点选择器：Local 或任意 SSH 主机
  → 用户分别确认左右端点
      → 选择 Local：直接打开本地文件系统
      → 选择远端主机：检查/建立该侧 OpenSSH master
          → 能免密：直接建立
          → 失败/需要密码/OTP/host key：留在 SFTP 错误页
              → a：临时把终端交给 ssh 认证，完成/失败后回到 SFTP
              → r：重新快速尝试
              → o / esc：重新选择端点
  → 启动该侧 SFTP 数据通道，加载目录
  → 两侧都 ready 后：双栏浏览、选择文件
  → c：把当前侧选中项复制到另一侧
  → 预扫描 → 冲突处理 → 传输队列 → 进度
  → 切回 Hosts 或 Transfers：两侧会话和传输继续在后台运行
  → Ctrl+W 关闭两侧；q 从 SFTP 回到 Hosts
```

主机列表默认操作：

- `Enter` / 双击：打开终端。
- 点击顶部 `SFTP` tab，或按 `2` / `Tab`：只打开 SFTP 工作区，不自动连接主机。
- 左右两侧分别选择 Local 或 SSH 主机；选择远端后才建立连接。
- 已有 SFTP 端点时，切换顶部 `SFTP` tab 会回到现有工作区；`o` 可重新选择当前侧端点。
- 顶部 `Transfers` tab：全局传输队列，可从任意 tab 进入。
- P1 增加主机操作菜单，兼容纯鼠标用户。

### 2.3 顶部 Tab Bar 与全局导航

#### FR-NAV-01 一级 Tab

一级导航使用固定顶部 Tab Bar，参考 opencode-cli 的会话 tab 交互：

```text
 sshtui   [ Hosts ]   SFTP   Transfers                   ~/.ssh/config
```

- P0 固定三个一级 tab：
  - `Hosts`：主机列表。
  - `SFTP`：左右两个端点的 SFTP 工作区；打开时只显示端点选择器。
  - `Transfers`：全局传输队列。
- SFTP tab 标题保持 `SFTP`；顶部状态/底部状态显示左右端点，例如 `Local ↔ dev-a`。
- `Transfers` 有活动任务时显示数量徽标，例如 `Transfers (2)`。
- 当前 tab 使用高亮/下划线；非活动 tab 保持可点击。

#### FR-NAV-02 切换与进入

- 鼠标点击 tab。
- `Tab` / `Shift+Tab`：下一个/上一个顶部 tab。
- `Ctrl+Tab` / `Ctrl+Shift+Tab`：同上的别名（参考 opencode-cli）。
- `1` / `2` / `3`：直接切换到 `Hosts` / `SFTP` / `Transfers`；在输入框或弹窗中数字键仍按输入处理。
- `SFTP` tab 的进入行为：
  - 打开 SFTP tab：只初始化左右端点选择器，不建立连接。
  - Hosts 中选中的主机只作为左侧候选的高亮建议，不会自动连接。
  - 左右两侧分别选择 Local 或 SSH 主机；只有确认端点后才建立连接。
  - 重新选择当前侧端点使用 `o`；关闭两侧使用 `Ctrl+W`。

#### FR-NAV-03 生命周期

- 切换 tab **不关闭** SFTP 端点，不取消传输。
- 传输在后台继续；回到 `SFTP` 或 `Transfers` 时刷新进度。
- 在 Hosts 启动原生终端时，顶部 tab bar 随 TUI 一起暂停；ssh 退出后回到 Hosts。
- `q`：
  - 在 `Hosts`：退出程序；若有活动 SFTP/传输，先确认。
  - 在 `SFTP` / `Transfers`：回到 `Hosts`，保留后台会话。
- `Ctrl+W`：关闭左右两侧 SFTP 端点并清空工作区；有活动传输时先确认。
- 应用退出时统一清理左右两侧 SFTP 会话、master、socket 和临时文件。
- P1 支持多个 SFTP 会话 tab：`[Hosts] [SFTP: dev-a] [SFTP: prod-a] [Transfers]`，并支持 `Ctrl+Shift+T` 恢复最近关闭的会话。

### 2.4 Terminal 功能需求

#### FR-T-01 配置发现与解析

- 默认读取 `~/.ssh/config`；支持 `--ssh-config` 指定其他路径。
- 支持 `Include`：
  - 支持 `~` 展开。
  - 支持 glob，例如 `~/.ssh/config.d/*`。
  - 相对路径按 OpenSSH 语义解析到 `~/.ssh`。
  - 递归 Include，限制深度并检测循环。
  - Include 文件不存在时静默忽略（符合 ssh 行为）。
- 支持 `Host` 后跟多个别名：`Host a b c` 生成三条可连接记录。
- 跳过通配符别名（`Host *`、`Host *.internal`）作为列表项，但它们仍参与默认值计算。
- 重复 alias 以第一次出现为准。
- 解析字段：`HostName`、`User`、`Port`、`IdentityFile`、`ProxyJump`；`ProxyCommand` 仅用于识别并排除，不做连接支持。
- 有效 `ProxyCommand` 不为空且不是 `none` 的主机标记为 unsupported，不进入可连接列表；在警告和 `--list --json` 中说明原因。
- `ProxyJump` 属于常规配置，继续由系统 ssh 原生支持。
- 默认值仅用于展示：`HostName=alias`、`User=$USER`、`Port=22`。
- `Match` 块 P0 不支持：跳过并给出 warning，不影响其他主机；连接仍由 ssh 自己解析。
- 拒绝 alias 以 `-` 开头或包含控制字符，避免参数注入。

**验收**：使用包含 `Include ~/.ssh/config.d/*` 的 fixture，能列出所有子配置文件中的常规主机；GitHub 类条目被识别；`User=root` 的自建 git 主机不被误伤；含 `ProxyCommand` 的主机被排除并有 warning。

#### FR-T-02 列表与搜索

- 卡片式布局，一行显示多张卡片；每张展示 alias、`host:port`、user、状态徽标（`jump`、`git`、`hidden`）。
- 按配置来源文件名分组：`~/.ssh/config` 显示为 `config`，`config.d/work` 显示为 `work`；不同路径但相同文件名合并为一组。
- 组与组之间用一条带组名的横线分隔；组内保持配置出现顺序。
- `←/→` / `h/l` 按卡片移动，`↑/↓` / `j/k` 按行移动；窄终端自动减少列数。
- 默认按配置出现顺序排序，支持 `sort=alpha`。
- `/` 进入搜索，大小写不敏感的子串匹配 alias、hostname、user。
- 搜索、切换隐藏项后保持当前选中主机，而不是保持数组下标。
- 底部展示总数、隐藏数、快捷键提示。
- 空配置、无匹配、全部被过滤要有不同的空状态文案。

#### FR-T-03 Git 类配置过滤

自动隐藏满足以下任一条件的主机：

1. `HostName` 命中已知代码托管域名（含子域）。
2. `User == git` 且 `hide_user_git=true`。

默认域名：

`github.com`、`gitlab.com`、`bitbucket.org`、`gitee.com`、`codeberg.org`、`ssh.dev.azure.com`、`vs-ssh.visualstudio.com`。

关键约束：

- **不能仅凭 alias 包含 `git` 就过滤**，否则会误杀自建 Git 服务器/普通服务器。
- 被隐藏的条目仍保留在内存中，按 `a` 可立即展开，不重新解析。
- 展开后隐藏项用暗色显示，并标注隐藏原因。
- 配置支持 `force_show` / `force_hide`，匹配 alias 或 hostname，`force_show` 优先。
- `--all` 启动时展开自动隐藏项；强制隐藏项仍保持隐藏。

#### FR-T-04 交互

键盘：

| 按键 | 行为 |
|---|---|
| `↑/↓`、`j/k` | 移动 |
| `g/G` | 顶部/底部 |
| `PgUp/PgDn` | 翻页 |
| `/` | 搜索 |
| `Esc` | 清空搜索 / 退出搜索 |
| `Enter` | 连接当前主机 |
| `Tab` / `2` | 切换到 SFTP tab；只打开端点选择器，不自动连接 |
| `a` | 显示/隐藏 git 类条目 |
| `r` | 重新读取配置 |
| `w` | 查看解析警告 |
| `q` / `Ctrl+C` | 退出 |

鼠标：

- 单击选中。
- 双击（400ms 内同一行）连接终端。
- 滚轮滚动。
- 配置 `mouse=false` 或 `--no-mouse` 可关闭，避免 tmux/终端鼠标捕获问题。

#### FR-T-05 终端连接

- 使用系统 `ssh`，通过 `tea.ExecProcess` 释放终端并把 stdin/stdout/stderr 交给 ssh。
- 只传 alias：`ssh <alias>`；不在 TUI 内解析密码、私钥、host key。
- 使用 `--ssh-config` 时，连接命令附加 `-F <path>`，保证与列表读取的是同一份配置。
- 支持全局 `extra_args`，例如 `["-o", "ServerAliveInterval=30"]`。
- 不通过 shell 拼接命令，避免注入。
- ssh 退出后 TUI 恢复，显示 `exit 0` / `exit 255` 提示。
- `return_after_connect=false` 时，断开后直接退出程序。

#### FR-T-06 应用配置

默认路径：`$XDG_CONFIG_HOME/sshtui/config.toml`，未设置时用 `~/.config/sshtui/config.toml`。文件不存在时使用默认值，不强制生成。

#### FR-T-07 错误与刷新

- 配置文件不存在：提示路径，并告知可用 `--ssh-config`。
- 单个 Include 文件不可读：warning，不阻塞其他主机。
- 含 `ProxyCommand` 的主机：不进入列表，产生 warning；按 `w` 查看，`--list` 显示 unsupported 原因。
- 有解析警告：顶部显示 `! 2 warnings`，按 `w` 查看。
- 全部主机被过滤：提示“按 a 显示”，不显示为空白错误。
- 全部主机因 `ProxyCommand` 被排除：空状态明确说明“不支持 ProxyCommand”，不误导为配置为空。
- `r` 重新加载后保留搜索词和当前选中 alias。
- 找不到 ssh 可执行文件：启动时直接报错。

### 2.5 SFTP 功能需求

#### FR-S-01 会话建立

- 打开 SFTP tab **不建立任何连接**，只显示左右两侧端点选择器。
- 左右端点各自选择 Local 或 SSH 主机；选择远端后才建立该侧会话。
- 快速 master 建立失败时**不自动把终端交给 ssh**；错误留在 SFTP 视图。
- 在错误侧按 `a` 才执行交互式 ssh 认证（密码/OTP/host key），完成后回到 SFTP；`r` 重试快速路径，`o`/`esc` 重新选择端点。
- 使用系统 OpenSSH 完成认证、host key 校验、ProxyJump、2FA。
- `ProxyCommand` 主机在列表阶段已被排除，不进入 SFTP 连接流程。
- 同一远端主机不能同时作为左右端点；左右远端会话各自使用独立 master。
- 认证失败、host key 变化、SFTP 子系统未开启时，展示 ssh 错误摘要。
- 不自动使用 `StrictHostKeyChecking=no`。

#### FR-S-02 双栏浏览

- 左右栏是独立端点；每侧可以是 Local 或一个 SSH 主机。
- Local 起始目录可配置为当前工作目录、home 或指定路径；远端起始目录为远端 home。
- 每栏展示：名称、大小、修改时间、权限。
- 目录优先排序；支持名称排序。
- 支持隐藏文件开关、当前目录过滤、`Ctrl+L` 跳转路径。
- 目录加载异步进行；切换目录时取消旧请求，避免慢连接卡住界面。
- 文件名中的 ANSI/控制字符必须在显示前清理，防止终端转义注入。
- 宽 < 80 时切换为单栏，`←/→` 或 `Ctrl+O` 切换左右侧。

#### FR-S-03 选择与操作

- 方向键/`j/k` 移动，`PgUp/PgDn` 翻页。
- `Space` 多选，`Ctrl+A` 全选当前目录。
- `←/→` 或 `Ctrl+O` 切换左右侧；`Tab` / `Shift+Tab` 用于顶部 tab 切换。
- 在端点选择器中：`↑/↓` 选择、`Enter` 连接；`o` 重新选择当前侧端点。
- `Enter` 进入目录，`Backspace` 返回上级。
- 鼠标：单击选中，双击目录/端点进入，滚轮滚动。
- 切换目录清空当前选择，避免误传。

#### FR-S-04 复制传输

- 两侧都 ready 后，在任意一侧按 `c`：把该侧选中项复制到另一侧当前目录。
- 支持 Local → Remote、Remote → Local、Remote → Remote、Local → Local 的通用复制。
- 支持多选、目录递归、保留目录结构、空目录。
- 传输前异步预扫描，计算文件数/总字节；扫描可取消。
- 默认不跟随符号链接，遇到 symlink 跳过并记录 warning（P1 支持按链接复制）。
- 文件采用“临时文件 + 完成后重命名”的方式，避免中断后破坏已有目标文件。
- 传输完成后校验目标文件大小；不一致标记失败。
- 单文件失败不终止整个队列，最后给出成功/失败汇总。

#### FR-S-05 传输队列

- 每个“用户操作”是一个 Job，例如“上传 `dist/` 到 `/var/www`”。
- 队列展示方向、源/目标、总大小、已完成、百分比、速度、ETA、状态。
- 并发传输数默认 2，可配置 1–4。
- 支持取消单个 Job、取消全部。
- 队列关闭后传输继续，界面通过定时快照刷新，不靠高频消息刷屏。
- 切换顶部 tab 不取消传输；`Transfers` tab 显示全局队列和活动数量。
- 关闭两侧或退出程序时，如果仍有传输，必须明确询问“等待/取消/留下”。

#### FR-S-06 文件操作

- P0 本地和远程都只支持：新建目录、刷新。
- P0 **不提供删除、重命名**；避免在终端里误操作远端文件。
- 冲突策略里的 `rename` 是“目标已存在时自动生成新文件名”，不是用户手动重命名功能。
- P1 再增加删除、重命名、权限编辑、mtime 保留、符号链接操作。
- P1 删除目录需要显示文件数量/大小并二次确认；正在被传输的源文件/目标路径禁止重命名或删除。

#### FR-S-07 冲突处理

默认策略 `ask`，可配置：

- `overwrite`：覆盖。
- `skip`：跳过已存在。
- `rename`：自动生成 `name (1).ext`。
- `ask`：弹窗选择，并支持“应用到本次全部冲突”。

目录冲突默认合并；文件与目录类型冲突时报错，不自动删除。

#### FR-S-08 错误与断线

- master 建立失败：展示 ssh stderr 摘要，提供重试/返回。
- SFTP 子系统不可用：明确提示，而不是一直转圈。
- 网络中断：标记会话断开，暂停/失败队列，允许重新连接（P1 自动重连）。
- 本地权限不足、磁盘满、远端权限不足：按文件记录错误，不丢失整个队列。
- 会话清理失败不能阻塞程序退出；保留日志和残留提示。

#### FR-S-09 安全要求

- 密码、OTP、passphrase 不经过 Go 应用，不写入日志，不缓存。
- master control socket 目录权限 `0700`，socket 生命周期与应用一致。
- 不额外放宽 host key 校验策略。
- 文件路径操作不经过 shell。
- 文件名显示前清理控制字符；实际路径保留原始值。
- 覆盖等破坏性操作必须按冲突策略明确确认；P1 删除操作必须二次确认。

### 2.6 UI 设计

#### 主机列表（按配置文件分组的卡片网格）

```text
 sshtui   [ Hosts ]   SFTP   Transfers                      22 hosts
──────────────────────────────────────────────────────────────────────
╭──────────────────────╮ ╭──────────────────────╮ ╭──────────────────────╮
│ dev-a                  │ │ prod-a                   │ │ prod-b               │
│ 192.0.2.10  alice    │ │ 203.0.113.20  root │ │ 198.51.100.30  root  │
╰──────────────────────╯ ╰──────────────────────╯ ╰──────────────────────╯
╭──────────────────────╮ ╭──────────────────────╮ ╭──────────────────────╮
│ git.internal.example         │ │ backend …  │ │ bastion-app          │
│ 203.0.113.50  root  │ │ 198.51.100.40  user │ │ 10.0.0.40  root   │
╰──────────────────────╯ ╰──────────────────────╯ ╰──────────────────────╯
─ config ─────────────────────────────────────────────────────────────
╭──────────────────────╮ ╭──────────────────────╮
│ dev-a                  │ │ prod-a                   │
│ 192.0.2.10  alice    │ │ 203.0.113.20  root │
╰──────────────────────╯ ╰──────────────────────╯
 ↑↓/jk row  ←→/hl card  Tab tabs  / search  ⏎ terminal  a hidden  q quit
```

#### SFTP 端点选择（打开时）

```text
 sshtui   Hosts   [ SFTP ]   Transfers
──────────────────────────────────────────────────────────────────────
┌ Left: choose host ───────────────┐┌ Right: choose host ──────────────┐
│ ▸ Local filesystem    this machine││ ▸ Local filesystem    this machine│
│   dev-a       alice@192.0.2.10:22  ││   dev-a       alice@192.0.2.10:22  │
│   prod-a        root@203.0.113.20  ││   prod-a        root@203.0.113.20  │
└──────────────────────────────────┘└──────────────────────────────────┘
 ↑↓ choose · ⏎ connect · ←/→ side · Tab tabs · esc reselect · q back
```

> 打开 SFTP **不会**连接 Hosts 中选中的主机。左右两侧分别选择端点；可以选择两个不同服务器，也可以一侧选 Local。

#### SFTP 双栏（两侧已选择）

```text
 sshtui   Hosts   [ SFTP ]   Transfers
──────────────────────────────────────────────────────────────────────
┌ Left: dev-a  /root ────────────────┐┌ Right: prod-a  /var/www ─────────────┐
│ ..                               ││ ..                               │
│ ▸ deploy/                4.2K    ││  releases/             -  11:02  │
│   app.log                2.1M    ││  current -> releases/v3          │
│   package.json            812B   ││                                  │
└──────────────────────────────────┘└──────────────────────────────────┘
 ↑↓ move  ←/→ side  ⏎ open  ⌫ up  Space select  c copy
 n mkdir  / filter  h hidden  Ctrl+L path  t transfers  q back
```

> P0 不提供删除/重命名入口；只保留新建目录和刷新。

#### 传输队列

```text
 sshtui   Hosts   SFTP   [ Transfers ]                      2 running
──────────────────────────────────────────────────────────────────────
 2 running · 42%
 ┌──────────────────────────────────────────────────────────────┐
 │ ↑ deploy.tar.gz     18.2/42.0 MB   2.1 MB/s   ETA 00:11     │
 │ ↓ logs/ (128 files)  4.1/8.0 MB    900 KB/s   ETA 00:04     │
 │ ✓ config.yml         1.2/1.2 KB    done                     │
 └──────────────────────────────────────────────────────────────┘
 c cancel job   C cancel all   Enter details   q back
```

#### 窄终端

- 宽 < 80：单栏显示，`←/→` 或 `Ctrl+O` 切换左右侧；`Tab` 始终切换顶部 tab。
- 高 < 20：隐藏次要列和帮助行，保留路径、文件列表、状态。
- 最小可用尺寸：30 列 × 10 行；低于该尺寸显示提示。

### 2.7 快捷键汇总

#### 全局 / 顶部 Tab Bar

| 按键 | 行为 |
|---|---|
| 鼠标点击 tab | 切换一级页面 |
| `Tab` / `Shift+Tab` | 下一个/上一个顶部 tab |
| `Ctrl+Tab` / `Ctrl+Shift+Tab` | 下一个/上一个 tab（别名） |
| `1` / `2` / `3` | 直接切换到 Hosts / SFTP / Transfers（输入框/弹窗内除外） |
| `q` | Hosts 中退出程序；其他 tab 回到 Hosts（保留后台会话） |
| `?` | 当前页面帮助 |

#### 主机列表

| 按键 | 行为 |
|---|---|
| `↑/↓`、`j/k` | 按行移动卡片 |
| `←/→`、`h/l` | 按卡片移动 |
| `g/G` | 顶部/底部 |
| `/` | 搜索 |
| `Enter` | 打开终端 |
| `Tab` / `2` | 切到 SFTP tab；只打开端点选择器，不自动连接 |
| `a` | 显示/隐藏 git 类主机 |
| `r` | 重新加载配置 |
| `w` | 警告详情 |
| `q` / `Ctrl+C` | 退出（有后台会话/传输时确认） |

#### SFTP

| 按键 | 行为 |
|---|---|
| `↑/↓`、`j/k` | 移动；端点选择器中切换候选项 |
| `PgUp/PgDn`、`g/G` | 翻页/顶部/底部 |
| `←/→` / `Ctrl+O` | 切换左右侧 |
| `Ctrl+W` | 关闭左右两侧（有活动传输时确认） |
| `Enter` | 选择端点 / 进入目录 |
| `Backspace` / `Ctrl+H` | 上级目录 |
| `Space` | 多选 |
| `Ctrl+A` | 全选当前目录 |
| `c` | 把选中项复制到另一侧 |
| `a` | 当前侧连接失败时，在终端中交互认证 |
| `o` | 重新选择当前侧端点 |
| `n` | 新建目录 |
| `r` | 刷新 / 重试 |
| `/` | 过滤当前目录 |
| `h` | 隐藏文件开关 |
| `Ctrl+L` | 路径跳转 |
| `t` / `3` | 切换到传输队列 tab |
| `Esc` | 当前侧断开并回到端点选择器（不离开 SFTP） |
| `q` | 回到 Hosts（SFTP 会话保留在后台） |
| `?` | 帮助 |

#### 传输队列

| 按键 | 行为 |
|---|---|
| `↑/↓` | 选择 Job |
| `Enter` | 查看详情/错误 |
| `c` | 取消选中 Job |
| `C` | 取消全部 |
| `p` | 暂停/恢复（P1） |
| `R` | 重试失败（P1） |
| `q` | 返回 Hosts tab |

### 2.8 验收清单

| # | 场景 | 预期 |
|---|---|---|
| 1 | 读取当前 config | 除 `ProxyCommand` 主机外，`config.d/*` 中主机全部出现 |
| 2 | GitHub 类条目 | 默认隐藏，展开后标注 git 原因 |
| 3 | `User=root` 的自建 git 主机 | 默认显示，不被 alias 关键词误杀 |
| 4 | 含 `ProxyCommand` 的主机 | 不进入可连接列表；warning 和 `--list` 说明不支持 |
| 5 | 搜索 `dev-a` | 列表只剩匹配项，选中项不越界 |
| 6 | 按 `a` | 隐藏项立即出现/收起，无需重载 |
| 7 | 终端连接后远程 `exit` | TUI 恢复，显示退出码，可继续连接 |
| 8 | 连续 10 次终端连接/断开 | 终端无花屏、无鼠标状态残留 |
| 9 | 100 台主机启动 | < 200ms，无网络探测 |
| 10 | `--list --json` | 输出主机、隐藏原因和 unsupported 原因，便于脚本和排障 |
| 11 | SFTP 复制 100MB 文件 | 进度、速度、完成状态正常；远端 size 一致 |
| 12 | SFTP 复制整个目录 | 目录结构、空目录保留；取消后无残留临时文件 |
| 13 | SFTP 多选 20 个文件复制 | 队列统计正确，完成/失败数准确 |
| 14 | SFTP 目标已存在 | 按策略覆盖/跳过/自动改名，可应用到全部 |
| 15 | P0 SFTP 文件操作 | 仅支持新建目录和刷新；没有删除/重命名入口 |
| 16 | 含 ProxyJump 的主机 SFTP | 能建立，认证由原生 ssh 完成 |
| 17 | 密码/2FA 主机 SFTP | 失败后按 a 才交还终端；认证后恢复 SFTP |
| 18 | 未知 host key | 原生 ssh 提示，不自动接受 |
| 19 | SFTP 传输中网络断开 | UI 不崩溃；任务标记失败；可返回/重试 |
| 20 | 文件名含 ANSI 转义 | 显示被清理，不污染终端 |
| 21 | SFTP 窄终端 | 自动切单栏，不出现布局错乱 |
| 22 | 退出程序 | SFTP 子进程、master、socket、临时文件全部清理 |
| 23 | 点击顶部 SFTP tab | 只打开左右端点选择器；不建立任何连接 |
| 24 | 切换 Hosts / SFTP / Transfers | 会话不重连、不丢失；当前 tab 高亮正确 |
| 25 | 两侧已连接，复制时切到 Hosts | 传输继续，Transfers tab 显示活动数量徽标 |
| 26 | 在 SFTP tab 按 `q` | 回到 Hosts，两侧端点和传输保留在后台 |
| 27 | `Ctrl+W` 关闭 SFTP | 有活动传输时确认；关闭后两侧回到端点选择器 |
| 28 | 左右选择两个不同远端主机 | 两个独立 master/session；顶部显示 `A ↔ B` |
| 29 | 打开 SFTP 后直接按 q | 不建立任何 SSH/SFTP 连接 |
| 30 | Tab / Shift+Tab | 在 Hosts / SFTP / Transfers 顶部 tab 间循环 |
| 31 | Hosts 卡片网格 | 一行多卡；每卡显示 alias、IP/host、user；方向键按卡片移动 |
| 31a | Hosts 分组 | 按来源文件名分组（config/work/...），同名合并，横线分隔 |
| 32 | 打开 SFTP 后的左右端点 | 两侧显示 Local/host 选择器；未确认前不建立连接 |

---

## 3. 系统架构

### 3.1 总体架构

```text
┌──────────────────────────────┐
│          cmd/sshtui          │  CLI、参数、退出码
└──────────────┬───────────────┘
               │
     ┌─────────▼─────────┐      ┌────────────────────┐
     │  internal/appconfig│      │ internal/sshconfig │
     │  TOML 应用配置      │      │ 解析 + Include +    │
     └─────────┬─────────┘      │ 有效值计算          │
               │                └─────────┬──────────┘
               │                          │
               │                ┌─────────▼──────────┐
               │                │  internal/host     │
               │                │ 归一化 / 过滤 / 排序│
               │                └─────────┬──────────┘
               │                          │
               ▼                          ▼
     ┌──────────────────────────────────────────┐
     │              internal/ui                 │
     │  Bubble Tea model / update / view        │
     │  TabBar / HostList / SFTP / Transfers    │
     │  Dialogs                                 │
     └──────────┬───────────────────┬───────────┘
                │                   │
     ┌──────────▼────────┐  ┌───────▼────────────┐
     │ internal/launcher │  │ internal/openssh   │
     │ terminal ssh      │  │ master / socket    │
     └───────────────────┘  └───────┬────────────┘
                                    │
                            ┌───────▼────────────┐
                            │ internal/sftpsession│
                            │ ssh -s sftp + client│
                            └───────┬────────────┘
                                    │
                     ┌──────────────▼──────────────┐
                     │       internal/vfs          │
                     │ local / remote FS adapters  │
                     └──────────────┬──────────────┘
                                    │
                            ┌───────▼────────────┐
                            │ internal/transfer  │
                            │ queue / workers    │
                            └────────────────────┘
```

### 3.2 技术选型

| 层 | 选择 | 说明 |
|---|---|---|
| 语言 | Go 1.26 | 当前环境已安装；单二进制；并发模型适合传输 |
| TUI | Bubble Tea v2 + Lip Gloss | 键盘/鼠标/resize/alt-screen 成熟；`tea.ExecProcess` 支持终端接管 |
| 组件 | Bubbles textinput 等 | 只按需使用，文件列表自绘以支持双栏 |
| 应用配置 | TOML + `pelletier/go-toml/v2` | 可读、易扩展 |
| SSH 认证/传输 | 系统 OpenSSH | 复用 config、agent、2FA、host key；`ProxyJump` 原生支持 |
| SFTP 协议 | `github.com/pkg/sftp` | 结构化目录/文件操作；通过 `NewClientPipe` 接到 ssh 管道 |
| 主机列表解析 | 自研只读解析器 | 保留 Include 顺序、注释、源码位置，便于过滤与诊断 |
| 存储 | P0 无数据库 | P1 最近连接可用 JSON state |
| 平台 | macOS / Linux | Windows 作为 P2 |

**为什么不是纯 Go SSH**

`x/crypto/ssh` + `pkg/sftp` 可以完全控制认证和协议，但需要自行实现 IdentityFile、passphrase、ssh-agent、known_hosts、ProxyJump、2FA、证书等 OpenSSH 行为。即使不支持 ProxyCommand，纯 Go 方案的兼容性风险仍然明显更高。

**为什么不是系统 `sftp` CLI**

`sftp -b` 批处理无法提供稳定的结构化目录列表和细粒度进度；解析 `ls` 输出在文件名、时间格式、locale 上都很脆弱，不适合做可视化 TUI。

### 3.3 目录结构

```text
.
├── cmd/sshtui/main.go
├── internal/
│   ├── appconfig/        # 应用 TOML、默认值、路径
│   ├── sshconfig/        # tokenizer、parser、include、resolver
│   ├── host/             # Entry 模型、过滤、排序
│   ├── launcher/         # 终端 ssh 命令、退出码转换
│   ├── openssh/          # ControlMaster、socket、O check/exit
│   ├── sftpsession/      # ssh -s sftp 子进程 + pkg/sftp client
│   ├── vfs/              # FS 接口；local/remote 实现
│   ├── transfer/         # 预扫描、冲突、队列、worker、进度
│   └── ui/
│       ├── app/          # AppModel、TabBar、tab 生命周期与路由
│       ├── hostlist/     # 主机列表
│       ├── sftp/         # 双栏与 SFTP 对话框
│       └── transfers/    # 全局传输队列视图
├── testdata/configs/     # ssh_config fixtures
├── go.mod
└── README.md
```

### 3.4 数据模型

#### 主机

```go
type Entry struct {
    Alias         string
    HostName      string
    User          string
    Port          int
    IdentityFiles []string
    ProxyJump     string
    Tags          []string
    SourceFile    string
    SourceLine    int
    Unsupported   string // "" | "proxy-command"

    HiddenBy      string // "" | "git-provider" | "git-user" | "forced"
}

type LoadResult struct {
    Entries  []Entry
    Warnings []Warning
}

type Warning struct {
    File    string
    Line    int
    Message string
}
```

#### 顶部 Tab / 根模型

```go
type TabKind string

const (
    TabHosts     TabKind = "hosts"
    TabSFTP      TabKind = "sftp"
    TabTransfers TabKind = "transfers"
)

type Tab struct {
    Kind     TabKind
    Title    string // "Hosts" / "SFTP" / "Transfers"
    Badge    int    // 活动传输数
    Closable bool
}

type AppModel struct {
    ActiveTab  TabKind
    Tabs       []Tab
    HostList   hostlist.Model
    SFTP       *sftpscreen.Model // P0 单会话；P1 改为 []*sftpscreen.Model
    Transfers  *transfers.Model
    Width      int
    Height     int
    Toast      *Toast
}
```

P0 固定三个 tab；SFTP tab 的标题和是否可关闭随会话状态变化。P1 将 `SFTP` 从单指针改为会话 tab 列表，增加 `Ctrl+Shift+T` 恢复最近关闭会话。

UI 只持有 `all []Entry`、当前查询、`showHidden`、选中 alias 和光标位置；可见列表由派生函数计算。

#### 文件

```go
type FileInfo struct {
    Name      string
    Path      string
    Size      int64
    Mode      fs.FileMode
    ModTime   time.Time
    IsDir     bool
    IsSymlink bool
}
```

#### 传输

```go
type Direction int

const (
    Upload Direction = iota
    Download
)

type JobState int

const (
    JobQueued JobState = iota
    JobScanning
    JobRunning
    JobDone
    JobFailed
    JobCanceled
)

type Job struct {
    ID         string
    Direction  Direction
    Host       string
    SrcRoot    string
    DstRoot    string
    State      JobState
    TotalFiles int
    DoneFiles  int
    Failed     int
    TotalBytes int64
    DoneBytes  int64
    SpeedBps   float64
    StartedAt  time.Time
    ETA        time.Duration
    Err        error
}

type FileTask struct {
    JobID   string
    RelPath string
    Size    int64
    SrcPath string
    DstPath string
}
```

### 3.5 SSH 配置解析设计

解析器不追求 100% OpenSSH 语义，只覆盖“列出可连接主机”所需的部分。

#### 解析流程

```text
读取文件
  → 词法分析（处理引号、行内 # 注释、CRLF）
  → 按行解析 Host / Include / Key-Value / 普通注释
  → Include 原地展开，保留顺序
  → 提取所有字面量 alias
  → 对每个 alias 计算有效 HostName/User/Port/ProxyJump/ProxyCommand
  → 有效 ProxyCommand 不为 none → 标记 unsupported，排除出连接列表
  → 输出 Entry + Warnings
```

#### 关键语义

- **Include 必须原地展开**，不能拼到文件末尾，否则“首个匹配生效”的优先级会错。
- **首个匹配生效**：解析某个 alias 时，按配置顺序扫描所有块，第一个匹配且设置了该字段的值生效。

```sshconfig
Host *
    User root

Host prod
    HostName 10.0.0.5
```

上面 `prod` 的有效 User 是 `root`，因为 `Host *` 在前。如果只查 `Host prod` 自己的块，会错误显示当前系统用户。

- `IdentityFile` 可以出现多次，属于累加字段；其余字段按首值。
- `ProxyCommand` 只识别不执行：有效值非空且不为 `none` 时，该 alias 不进列表；`ProxyJump` 正常保留。
- `Host *.internal` 不作为列表项，但其 `User`、`Port` 等仍参与匹配。
- `Host a b` 拆成两个 alias，共用同一块配置。
- 通配符和反向匹配 `!pattern` 参与解析，但不生成独立列表项。
- 注释默认忽略；P1 支持紧挨在 `Host` 上方的 `# @tui:tag=...`、`# @tui:hide` 注解。
- `Match` 块 P0 跳过并记录 warning。
- `/etc/ssh/ssh_config` P0 不读取；展示值与实际连接值可能有极小差异，但连接行为不受影响。P1 可用 `ssh -G <alias>` 校准详情。

#### 为什么可以自研解析器

列表只需要 alias；HostName/User/Port 是展示信息。即使解析器对复杂默认值判断不完美，最终执行 `ssh <alias>` 仍然 100% 由 OpenSSH 解析，连接不会错。自研的收益是可以保留 Include 顺序、源码位置、注释注解和自定义告警，不受第三方库 API 限制。

### 3.6 Git 过滤设计

```text
for entry in entries:
    if match(force_show, alias, hostname):  visible(forced)
    else if match(force_hide, alias, hostname): hidden("forced")
    else if hide_git_like && is_git_domain(hostname): hidden("git-provider")
    else if hide_user_git && user == "git": hidden("git-user")
    else visible
```

域名匹配采用“完全相等或后缀匹配”：

```text
hostname == "github.com" || hostname endsWith ".github.com"
```

这样 `github.com`、`ssh.github.com`、`gist.github.com` 都命中，而自建域名或 IP 不会被域名规则误杀。

**为什么默认加 `User == git`**：git 用户通常是非交互账号，登录进去也没有 shell。自建 Git 服务也一样，隐藏是合理的。若真有交互式 `git` 账号，用 `force_show` 或关闭 `hide_user_git`。

**ProxyCommand 不是可切换的过滤项**：含有效 `ProxyCommand` 的主机在进入过滤阶段前就被标记为 unsupported，不参与 `a` / `--all` 展开，也不能连接；只在 warning 和 `--list --json` 中显示原因。`ProxyJump` 不受影响。

### 3.7 Terminal 连接生命周期

```text
用户按 Enter
  → launcher 校验 alias
  → exec.Command("ssh", [extra args..., alias])
  → tea.ExecProcess(cmd, callback)
      → Bubble Tea 释放终端
      → ssh 接管 stdin/stdout/stderr
      → 用户登录、执行命令、退出
  → callback 收到 *exec.ExitError / nil
  → TUI 恢复 alt-screen 和输入模式
  → 显示 "disconnected (exit N)"
```

要点：

- 不使用 `sh -c`，不拼接字符串。
- alias 作为独立 argv 传入；拒绝 `-` 开头和控制字符。
- 不主动加 `-t`，终端本身是 tty，ssh 会自行分配。
- `SSH_AUTH_SOCK`、`TERM` 等环境变量完整继承。
- 使用自定义配置时：`ssh -F /path/to/config <alias>`。
- ssh 运行期间，`Ctrl+C` 由 ssh 处理，不会直接杀掉 TUI。
- ssh 退出后不自动重读配置；按 `r` 手动刷新，避免连接过程中误改文件造成列表跳动。

### 3.8 SFTP 会话架构

#### 3.8.1 核心决策

使用 **OpenSSH ControlMaster + `pkg/sftp` 管道**：

1. 系统 OpenSSH 建立 master，完成认证、host key、ProxyJump、2FA。
2. 通过 control socket 启动 SFTP 子系统，避免二次认证。
3. Go 侧通过 `pkg/sftp.NewClientPipe` 解析 SFTP 协议，获得结构化目录和文件操作。
4. P0 每个应用一个 SFTP 工作区，工作区内左右各一个端点；每个远端端点使用独立 master/session。顶部 `SFTP` tab 只是视图，切换 tab 不关闭端点。
5. 关闭 SFTP（`Ctrl+W`）或退出应用时，关闭两侧 SFTP 子进程和 master。

#### 3.8.2 建立 master

快速路径：

```bash
ssh -M -S <socket> \
    -o ControlPersist=10m \
    -o BatchMode=yes \
    -f <alias> true
```

- 进程脱离 controlling tty（Go 侧 `Setsid`），确保任何密码提示不会意外打断 TUI。
- 只有 host key 已信任、key 无口令或 ssh-agent 可用时才会成功。
- `ControlPersist` 作为崩溃后的兜底：master 在最后一个客户端断开后自动退出。

交互回退：

```bash
ssh -M -S <socket> \
    -o ControlPersist=10m \
    -f <alias> true
```

- 通过 `tea.ExecProcess` 执行，不加 `BatchMode`。
- 用户看到原生 ssh 的密码、OTP、host key 提示。
- 认证完成后 ssh 自行后台化，TUI 恢复。
- 密码不经过 Go 代码，不存储。

检查 master：

```bash
ssh -S <socket> -O check <alias>
```

正常关闭：

```bash
ssh -S <socket> -O exit <alias>
```

#### 3.8.3 启动 SFTP 数据通道

```bash
ssh -S <socket> -T \
    -o BatchMode=yes \
    -s <alias> sftp
```

- `-T`：不分配 tty。
- `-o BatchMode=yes`：master 异常时快速失败，避免在管道里等待密码。
- `-s`：请求 SFTP 子系统。
- stdin/stdout 接到 `pkg/sftp`，stderr 单独捕获到 ring buffer。
- 如果使用自定义配置，所有命令都加 `-F <path>`。
- SFTP 子进程的 stderr 不能直接写终端，否则会污染 alt-screen。

#### 3.8.4 认证安全

- 不自动接受未知 host key。
- 不覆盖用户的 `StrictHostKeyChecking` 策略。
- 不读取私钥内容。
- 不把密码/OTP 写入日志。
- 快速路径设置 `BatchMode=yes` 并脱离 tty，避免任何隐藏提示卡住或污染界面。
- control socket 目录权限 `0700`，使用每进程独立临时目录。
- socket 路径保持短，满足 Unix domain socket 长度限制。

#### 3.8.5 为什么适合当前配置

- `IdentityFile`、passphrase、ssh-agent：原生 ssh 处理。
- `ProxyJump`：原生 ssh 处理。
- `ProxyCommand`：解析阶段排除，不进入连接流程。
- 2FA / keyboard-interactive：原生 ssh 处理。
- host key / known_hosts：原生 ssh 处理。
- 自定义 `~/.ssh/config`：通过 `-F` 保持与列表一致。
- SFTP 目录、进度、取消：Go 侧完全掌控。

### 3.9 传输引擎

#### 3.9.1 FS 抽象

```go
type FS interface {
    List(cprod-a context.Context, dir string) ([]FileInfo, error)
    Stat(cprod-a context.Context, path string) (FileInfo, error)
    Open(cprod-a context.Context, path string) (io.ReadCloser, error)
    Create(cprod-a context.Context, path string, mode fs.FileMode) (io.WriteCloser, error)
    Mkdir(cprod-a context.Context, path string) error
    Rename(cprod-a context.Context, oldPath, newPath string) error
    Remove(cprod-a context.Context, path string) error
    RealPath(cprod-a context.Context, path string) (string, error)
}
```

- `LocalFS` 用 `os` / `filepath`。
- `RemoteFS` 包装 `pkg/sftp.Client`，路径一律使用 POSIX `/`。
- 复制方向由当前侧决定：ActiveFS → OtherFS；两侧可以是 Local 或 Remote。
- `Rename` / `Remove` 保留在接口中：`Rename` 用于临时文件原子落盘，`Remove` 用于失败清理和 P1 删除；P0 UI 不暴露删除/重命名。
- 传输引擎只依赖接口，便于用内存 FS 做单测。

#### 3.9.2 预扫描

```text
选中的源
  → Lstat（不跟随 symlink）
  → 目录递归遍历
  → 生成 manifest: 相对路径、大小、mode、是否目录
  → 检查目标冲突
  → 用户确认策略
  → 入队
```

目录传输默认只传普通文件和目录；symlink、socket、device 跳过并记录 warning。

#### 3.9.3 队列与并发

- 一个 Job 对应用户的一次复制操作。
- Job 内部拆成文件任务，由全局 worker pool 执行。
- 队列服务是应用级的，不归属于某个 tab；切换 Hosts/SFTP/Transfers 不取消任务。
- 默认 2 个并发文件；目录创建先于文件写入。
- UI 每 100–200ms 拉取一次队列快照，避免大量进度消息压垮 Bubble Tea 事件循环。
- 进度 = 已传输字节 / manifest 总字节；速度用滑动窗口/EWMA 计算。
- 任务失败记录错误并继续；致命连接错误则终止剩余任务。
- 默认支持取消单个/全部 Job；暂停、重试、续传放 P1。

#### 3.9.4 文件写入

- 下载：目标目录创建临时文件 → 写入 → 校验大小 → rename 覆盖目标。
- 上传：远端目标目录创建临时文件 → 写入 → `PosixRename`（不支持则回退）→ 覆盖目标。
- 取消/失败：关闭句柄，删除临时文件；已有目标文件不受影响。
- 这样即使传输中断，也不会留下“半个正式文件”。

#### 3.9.5 大文件与内存

- 流式复制，使用固定大小 buffer，绝不把整个文件读入内存。
- 支持取消上下文。
- 大目录只虚拟化渲染可见行；P1 再做分页/懒加载。
- 并发数可配置，避免远端 `MaxSessions`/带宽被耗尽。

### 3.10 UI 状态与事件模型

```text
AppModel / TabBar
  ├─ Hosts tab
  │    └─ Enter → tea.ExecProcess(ssh) → 返回 Hosts
  │
  ├─ SFTP tab
  │    ├─ init → LeftPicker + RightPicker（不连接）
  │    ├─ 选择 Local → LocalFS
  │    ├─ 选择远端 → CheckMaster / FastMaster / AuthHandover
  │    ├─ open side → SSH SFTP session
  │    └─ 两侧 ready → Copy / Conflict / Mkdir / Path dialogs
  │
  └─ Transfers tab
       └─ 全局队列快照 / 取消 / 详情
```

关键点：

- `AppModel` 持有三个一级 tab 和共享的 `Transfers` 服务；SFTP 左右端点归应用级服务所有，不随 tab 切换销毁。
- 切换 tab 只改变可见视图，不触发重连、不取消传输。
- SFTP tab 标题保持 `SFTP`，顶部状态显示 `<left> ↔ <right>`；`Transfers` tab 显示活动任务徽标。
- 在 Hosts 启动终端时，`tea.ExecProcess` 暂停 TUI；ssh 退出后回到 Hosts，后台 SFTP/传输不受影响。
- `Ctrl+W` 关闭左右两侧；关闭前先处理活动传输（确认等待/取消）。
- 所有磁盘/SFTP IO 都放在 `tea.Cmd` 或后台 worker，不阻塞 `Update`。
- 目录加载带 generation/request ID，丢弃过期结果。
- 传输进度用定时快照，不用每个字节发消息。
- 退出时统一 `context.Cancel`、等待 worker、关闭 sftp client、关闭 ssh 子进程、`-O exit`、删除 socket 目录。
- 文件名显示前清理控制字符；实际路径不受影响。
- 模态框优先级明确：确认框 > 冲突框 > 输入框 > 普通按键。
- 鼠标命中区域在 `View` 布局时计算，窗口 resize 后重新计算；顶部 tab 优先级高于内容区点击。
- P1 多 SFTP 会话时，tab 列表从 `Tab` 固定项扩展为动态会话 tab，传输服务仍保持全局。

### 3.11 应用配置

```toml
# ~/.config/sshtui/config.toml

ssh_config = "~/.ssh/config"
ssh_binary = "ssh"
sort = "config"                    # config | alpha
mouse = true
connect_on_single_click = false    # 默认双击连接
return_after_connect = true
extra_args = []                    # 例如 ["-o", "ServerAliveInterval=30"]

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
force_show = []                    # 例如 ["git.internal.example"]
force_hide = []                    # 例如 ["prod-*"]

[sftp]
enabled = true
local_start = "cwd"                # cwd | home | absolute path | ~/path
transfer_workers = 2               # 1-4
conflict = "ask"                   # ask | overwrite | skip | rename（自动解决冲突）
show_hidden = false
atomic = true                      # 临时文件 + rename
control_persist = "10m"            # master 崩溃兜底
# follow_symlinks = false          # P1
```

### 3.12 CLI

```bash
sshtui                       # 打开 TUI
sshtui --all                 # 展开自动隐藏的 git 类主机
sshtui --ssh-config ~/.ssh/config
sshtui --config ~/.config/sshtui/config.toml
sshtui --list                # 输出解析结果，调试用
sshtui --list --json         # 含 hiddenBy、unsupported、warning，便于脚本
sshtui --no-mouse
sshtui --version
sshtui --sftp <alias>        # 直接打开该主机的 SFTP tab（P1）
```

### 3.13 错误处理

| 场景 | 处理 |
|---|---|
| 配置文件不存在 | 提示路径，告知 `--ssh-config`；允许进入空列表 |
| Include 文件不可读 | warning，继续解析其他文件 |
| 配置语法错误 | 尽量保留已解析主机 + warning；`--strict` 可失败 |
| ProxyCommand 主机 | 不进入列表；warning 汇总；`--list` 显示 unsupported |
| 无可见主机 | 区分“没有配置”“全部被 git 过滤”“全部因 ProxyCommand 排除” |
| ssh 不存在 | 启动时检查并报错 |
| 终端 ssh 退出非 0 | TUI 恢复后显示退出码 |
| master 建立失败 | 展示 stderr 摘要，允许重试/返回 |
| SFTP 子系统不可用 | 明确提示，不无限加载 |
| 网络中断 | 标记断开，失败/暂停队列，允许重连 |
| 本地/远端权限不足 | 按文件记录错误，队列继续 |
| 磁盘满 | 标记失败，保留已有目标文件 |
| 控制 socket 清理失败 | 不阻塞退出；记录残留 |
| 终端尺寸过小 | 显示最小尺寸提示 |

### 3.14 安全设计

- 不读取、不复制、不写入私钥。
- 不保存密码、OTP、passphrase。
- 密码/OTP 提示由原生 ssh 处理；Go 应用不可见。
- 不通过 shell 拼接本地或远端路径。
- alias 校验：非空、不能以 `-` 开头、不能包含控制字符。
- host key 校验完全交给 OpenSSH；不默认加 `StrictHostKeyChecking=no`。
- control socket 是“已认证能力”，目录权限必须 `0700`，生命周期尽量短。
- 覆盖必须按冲突策略明确确认；P1 删除操作必须二次确认；正在传输的路径禁止修改。
- 文件名显示前清理 ANSI/控制字符，避免终端转义注入。
- 默认不跟随 symlink，避免目录循环和越界读取。
- 日志不记录密码；调试日志包含主机名时提示用户注意。
- 应用不发送遥测；除 ssh/SFTP 外无网络请求。

### 3.15 性能设计

- 启动主机列表不发起网络请求。
- 解析 100–500 台主机目标 < 50ms。
- 文件列表只渲染可见行；搜索/过滤 O(n)，对 10k 条目仍可接受。
- 目录读取异步，带请求代次，避免旧结果覆盖新目录。
- 传输流式处理，固定 buffer，内存与文件大小无关。
- 并发传输默认 2，避免压满远端和本地磁盘。
- 进度快照 100–200ms 一次，避免 UI 消息风暴。
- P1 对超大目录做分页/懒加载；P0 先保证虚拟化渲染。

### 3.16 测试策略

#### 单元测试

- SSH 配置解析：Include、相对路径、循环 Include、通配符、多别名、重复 alias、引号、行内注释、CRLF、非法端口、`Match` 跳过。
- 过滤：GitHub 隐藏、自建 git 主机显示、`force_show` 优先、`force_hide` 生效。
- 路径映射：本地/远程路径拼接、相对路径、目录结构。
- 传输引擎：内存 FS、预扫描、冲突策略、临时文件清理、取消、失败继续、大小校验。
- UI model：导航、搜索、切换隐藏、窗口 resize、模态框优先级。
- 顶部 Tab：鼠标点击、`Tab`/`Shift+Tab`（`Ctrl+Tab` 别名）、`1/2/3` 直选、后台端点保留、传输徽标、`Ctrl+W` 关闭确认。
- 文件名清理：ANSI、控制字符、Unicode。

#### 集成测试

- 用 `pkg/sftp` 启动本地测试服务器，验证目录、读写、rename、错误。
- CI 中用临时 sshd 验证 master、`ssh -s sftp`、`-O check/exit`；没有 sshd 时跳过。
- 用假 ssh 脚本验证终端启动器 argv、退出码、无 shell 注入。

#### 手工测试

- 无口令 key、passphrase key、ssh-agent、密码、2FA。
- 未知 host key、host key 变化。
- ProxyJump 主机；ProxyCommand 主机被正确排除。
- iTerm2、Terminal.app、WezTerm、Kitty、tmux。
- 窗口 resize、窄屏、CJK 字符。
- 网络断开、kill master、kill SFTP 子进程。
- 大文件、大目录、磁盘满、权限拒绝。
- 退出/崩溃后的 socket、进程、临时文件清理。

#### 命令

```bash
go test -race ./...
go vet ./...
```

### 3.17 构建与分发

- 单二进制：`go build ./cmd/sshtui`。
- 版本注入：`-ldflags "-s -w -X main.version=..."`。
- 交叉编译：macOS/Linux，amd64/arm64。
- 分发：`go install`，后续可做 Homebrew tap。
- Windows：P2，需处理本地路径分隔符、OpenSSH 路径、终端鼠标差异。

### 3.18 里程碑

| 阶段 | 内容 | 状态 |
|---|---|---|
| M1 | 顶部 Tab 框架 + 主机列表 + 终端连接 | ✅ 已完成 |
| M2 | SFTP master 认证 + 双栏浏览 + tab 会话管理 | ✅ 已完成 |
| M3 | 传输引擎 + 队列 + 进度 + 冲突 | ✅ 已完成 |
| M4 | 新建目录 + 错误处理 + 测试 + 文档 | ✅ 已完成 |

P0 已完成；后续进入 P1（删除/重命名、暂停/重试/续传、符号链接、多会话等）。

### 3.19 风险与缓解

| 风险 | 影响 | 缓解 |
|---|---|---|
| 自研解析器与 OpenSSH 语义有偏差 | 展示 host/user/port 不准确 | alias 是连接契约；展示偏差可接受；P1 用 `ssh -G` 校准 |
| 首次 SFTP 认证需要切回原生 ssh | 界面短暂离开 TUI | 免密/agent 走快速路径；只有需要交互时才 handover，并明确提示 |
| ControlMaster 残留 socket/进程 | 后台连接泄漏 | 每进程独立临时目录、退出 `-O exit`、`ControlPersist` 兜底、启动清理 |
| 大目录/大文件导致卡顿 | 界面无响应 | 异步扫描、流式复制、虚拟化渲染、限制并发、可取消 |
| 远端 rename 不支持原子覆盖 | 覆盖过程有窗口期 | 优先 `PosixRename`，不支持时回退并提示 |
| ProxyCommand 主机被排除 | 用户找不到该主机 | 明确 warning；`--list` 显示 unsupported 原因；文档标注非目标 |
| tmux/终端鼠标异常 | 点击不可用 | 键盘优先；`mouse=false`/`--no-mouse` 兜底 |
| 切换 tab 后后台会话/传输状态复杂 | 资源泄漏、进度不同步 | 会话归应用级 service 管理；传输快照；tab 切换不重建；退出统一清理 |
| 主机列表隐私 | 屏幕暴露主机名 | 不发送遥测；日志默认关闭；用户可自行控制屏幕 |

---

## 4. 关键决策与待确认

已确认：

1. **技术栈**：Go + Bubble Tea v2。
2. **终端断开后行为**：回到 Hosts；可配置为直接退出。
3. **点击行为**：单击选中、双击连接终端；可配置单击直接连接。
4. **SFTP 入口**：顶部 Tab Bar；不使用主机列表的 `s` 快捷键。
5. **SFTP 端点**：P0 一个 SFTP 工作区，左右各一个端点（Local 或 SSH 主机）；P1 支持更多独立会话 tab。
6. **SFTP 认证方案**：OpenSSH ControlMaster + `pkg/sftp` 管道。
7. **SFTP P0 范围**：递归目录、多选、队列、冲突处理、新建目录；**不做删除/重命名**。
8. **ProxyCommand**：不支持；含有效 `ProxyCommand` 的主机不进入可连接列表。
9. **拖拽**：接受不支持 Finder 直接拖拽；使用双栏 + 快捷键/鼠标。
10. **项目名**：暂定 `sshtui`。

待确认：

- 无。后续实现中如有 API/交互细节变化，再补充决策记录。

---

## 5. 附录：关键命令速查

### Terminal

```bash
ssh <alias>
ssh -F <config> <alias>
```

### SFTP master

```bash
# 快速路径
ssh -M -S <socket> -o ControlPersist=10m -o BatchMode=yes -f <alias> true

# 交互回退（通过 tea.ExecProcess）
ssh -M -S <socket> -o ControlPersist=10m -f <alias> true

# 检查
ssh -S <socket> -O check <alias>

# 关闭
ssh -S <socket> -O exit <alias>
```

### SFTP 数据通道

```bash
ssh -S <socket> -T -o BatchMode=yes -s <alias> sftp
```

Go 侧：

```go
client, err := sftp.NewClientPipe(stdout, stdin)
```

---

## 6. 非目标

- 内嵌终端模拟器（需要完整 VT100/xterm、resize、scrollback、鼠标协议）。
- 密码保险库、密钥管理、自动生成密钥。
- 云端同步、团队共享。
- 修改 `~/.ssh/config` 的可视化编辑器（P1 仅打开 `$EDITOR`）。
- Telnet、串口、RDP。
- `ProxyCommand` 及依赖它的特殊跳板配置；常规 `ProxyJump` 仍支持。
- 从 Finder 直接拖拽文件到终端窗口。
- 远端 Shell 命令执行器、批量运维编排。

---

_本文档为设计草案，具体 API、快捷键和配置项可在实现阶段微调；核心架构决策保持稳定。_
