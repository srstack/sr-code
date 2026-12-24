# SR Code

[English](README.md) · [快速开始](#快速开始) · [支持的智能体](#支持的智能体) · [远程访问](#远程访问)

在一个浏览器里管理多个项目的编程 Agent。你可以在电脑上让 Codex 修复分页问题，让 Claude Code 跑另一个项目的测试，离开工位后用手机回答 Kimi 的问题，再回到会话查看改动和测试输出。

SR Code 运行在安装了 Agent 命令行工具、存放着项目代码的那台机器上。每个 Agent 沿用自己的登录信息、模型列表和工具。

![SR Code 展示示例会话中的代码改动、测试命令，以及其他工作区里等待处理和正在运行的任务](docs/screenshot.png)

*截图使用示例数据。点击回复上方的操作摘要，就能按执行顺序查看命令和文件改动。*

## 快速开始

先安装并登录至少一个[支持的智能体](#支持的智能体)，在项目中运行一次，让它创建会话目录。Linux 或 macOS 上构建需要 Git、Make、Go 1.25+、Node.js 24+ 和 [项目指定版本的 pnpm](frontend/package.json)。要使用会话终端，还需安装 `tmux`。

```sh
git clone https://github.com/srstack/sr-code.git
cd sr-code
make build
./srcode serve
```

构建会把网页资源打包进 **`./srcode`**。运行 `make install` 可将 `srcode` 安装到 Go 的可执行文件目录，通常为 `~/go/bin`。

从 `usher` 升级时，请更新已有服务的程序路径，保留原来的启动参数，尤其是 `--data-dir`。如果改用新服务，请先停止占用同一端口的旧服务。

1. 打开 [SR Code](http://127.0.0.1:7777)，点击 **New session**，或在 **Workspaces** 里继续已有会话。
2. 选择主机上的项目目录、Agent 和模型。模型支持时，还可以选择推理强度。
3. 发送前检查授权模式。第一条消息可以试试“这个项目的入口在哪里？哪些测试覆盖了它？”

> **网页新建会话默认开启 Auto。** 从第一条消息开始，SR Code 会自动允许普通工具请求，包括执行命令和修改文件。希望逐次审核时，先切到 **Ask**，再发送消息。Ask 处理 Agent 转交给 SR Code 的权限申请。需要你回答的问题或明确选择的选项仍会等待确认。已有会话保留各自的设置。

## 日常使用

| 想做什么 | 在哪里操作 |
| --- | --- |
| 找回一段对话 | 按 **Ctrl+K** 或 **Cmd+K**，按标题、目录或 Agent 搜索。在侧栏可以分别置顶会话或工作区。最后置顶的工作区排最前，其他工作区按最近活跃时间排列。 |
| 搜索会话内容 | 点聊天顶部的放大镜浏览提问，或搜索已加载的提问、回复和代码。点结果跳到原文。点 **Search all** 可直接搜索整段会话，无需逐页加载旧消息。 |
| 逐行反馈 | 在相关文件的 **Turn patch** 或 **Diff vs HEAD** 里点 **+** 勾选改动行，再点 **Add to draft**。可继续补充意见，确认后再发送。只读会话不提供此操作。 |
| 查看任务进度 | **Running** 列出运行中的任务，**Needs attention** 集中显示需要你处理的会话。在 **Settings** 里开启通知，离开页面后也能收到提醒。 |
| 查看自动任务 | 在侧栏主会话下分别展开 **Automations** 和 **Subagents**。会话列表的 **Automations** 标签可以查看所有未归档的执行记录。自动任务不影响工作区排序，也不计入 **Running** 和 **Unread**。需要审批时仍会出现在 **Needs attention**。 |
| 查看未读回复 | **Unread** 按完成时间从新到旧列出有未读回复的会话。看到会话底部，或在会话菜单中选择 **Mark as read**（手机端长按打开），即可标为已读。已读状态在设备间同步。 |
| 补充上下文 | 直接粘贴截图或添加附件。Agent 工作时可以排队发送后续消息，也能把排队中的消息移回输入框编辑，或将其移除。 |
| 检查代码改动 | 在 **Chat** 中展开操作摘要，查看工具输出和当时记录的补丁。切到 **Timeline** 查看事件顺序。打开相关文件可以只读预览，也能用 **Diff vs HEAD** 对比当前文件与 Git HEAD。 |
| 查看额度 | 点开 **Quota** 查看服务方提供的用量、余额和重置时间。DeepSeek API 余额显示在 **DeepSeek** 一栏。可选模型以当前 Agent 的模型选择器为准。 |

### 自动任务分组

定时脚本新建会话时，在首条用户消息开头写 `[automation parent=SESSION_ID] 检查构建`，把 `SESSION_ID` 换成同一 Agent 的主会话 ID。Claude Code、Codex exec、Kimi Code、DeepSeek Harness、OpenCode 2、Antigravity、Kiro（含只读的旧版日志）和 Pi 都支持这个约定。脚本负责调度，SR Code 根据会话记录归组。

独立任务可以只写 `[automation]`。找不到主会话或主会话单独归档时，可在默认折叠的 **Automations** 分组中查看任务。原生子代理关系优先。Pi 的普通分支保持独立，Antigravity 的镜像会话需要显式标记才能关联自动任务。

旧版 GitHub PR 监控脚本以 `Carry out one authorized monitoring pass on https://github.com/OWNER/REPO/pull/NUMBER` 开头。只有唯一一个主会话的脚本创建记录同时包含这段提示词、`codex exec` 和指回该会话的 `codex queue --thread`，SR Code 才会自动关联。普通手动执行的会话仍归入原工作区。

### 会话终端

点击输入框旁的终端按钮，在当前工作目录里启动 shell。每个会话有独立的 tmux 终端，收起面板后仍会运行，输入 `exit` 即可退出。

- **电脑**上可以直接打字，按 **Tab** 补全。选中文字时按 **Ctrl+C** 复制，没有选区时按 **Ctrl+C** 中断前台程序。用 **Shift+PageUp** 和 **Shift+PageDown** 翻阅最近 200 行历史。
- **触屏设备**默认显示命令框、**Run** 按钮和快捷键。右上角的键盘按钮可以切换输入方式，切换时 shell 会继续运行。

### 查看正在运行的任务

在网页或 Android 打开会话，就能看到智能体最近上报的状态，包括思考、输出文字、执行工具、重试和等待。连续 12 秒没有新文字时，**Responding** 会切换为 **Waiting for agent**。连续 90 秒没有新事件时，会显示已静默多久。有明确截止时间的定时任务会先倒计时，再计算静默时长。静默不会结束任务或自动发送下一条消息。

- **Antigravity** 显示定时等待、后台任务和每轮上报的用量。选择 **Review** 后，从下一条消息开始由 Antigravity 原生审核工具调用。**Ask** 和 **Allow all** 分别由 SR Code 请求确认和自动放行。
- **Codex** 显示工具上报的 MCP 进度。网页重新连上仍在运行的服务时，会恢复输出中的公开回复。
- **OpenCode 2** 只在模型声明支持时列出 **Persistent**。选择默认变体即可切回。

### 排队与插入

- 任务进行中，普通发送会排队。**Send next** 把选中消息提到队首，当前任务继续运行。原位编辑保留附件、模型和位置。另一端已修改的消息不会被旧编辑覆盖。
- **Insert now** 将草稿交给当前任务，网页快捷键为 Ctrl+Enter 或 Cmd+Enter。队列里的 **Insert** 可以直接插入某条待发消息，保留输入框中的草稿。两种插入都使用当前运行的模型，智能体可能要等工具结束才会处理。
- Codex、DeepSeek、Kimi Code、OpenCode 2、Kiro 新旧引擎和 Pi 已接入插入功能。Kimi 需要在连接时声明支持。DeepSeek 通过 SR Code 自己的 ACP 进程临时加载 Cordis 插件，加载失败时仍可正常排队。Claude Code 和 Antigravity 可用 **Send next** 安排下一轮。
- 如果无法确认某条排队消息是否已插入，自动发送会在该条消息处暂停。请先核对会话，再选择移除或重试。

发送后如果连接断开，客户端会先查回执。服务端在内存中最多保存 1,024 条回执，每条最多保留 15 分钟。若仍无法确认，尤其是服务重启后，请先核对会话再重发。

### 回顾会话

在网页或 Android 聊天页点放大镜。

- **Search all** 搜索全部已记录的提问、回复和代码，每页 30 条。**Reuse text** 把旧提问追加到草稿，**Quote** 引用回复、补丁或失败输出。两者都不会自动发送，也不会重新上传附件。
- **Plan** 展示 Agent 提供的结构化任务清单。**Current turn** 来自当前任务，**Latest recorded plan** 可能来自之前的对话。点刷新或再点一次标签即可更新。
- **Files** 按路径汇总会话里记录的编辑，最近修改的排在前面，跳过已报告失败的操作，不读取工作区文件。**Failures** 汇总失败的工具调用和已记录的命令、输出。长内容截取后会有提示。
- **Fork** 从所选回复另开会话，不回滚工作区文件。仅当 Claude Code、Codex 或 Pi 会话空闲、可写且有分支标识时显示。

在网页会话搜索或 Android 会话菜单中选择 **Export Markdown**，可以保存已记录的对话。文件包含工具命令、编辑和结果，分享前请检查敏感内容。私有推理、待发送草稿和附件内容不会导出。

## 支持的智能体

SR Code 启动时会在服务进程的 `PATH` 中查找各个 Agent。可以用启动参数指定程序路径（例如 `--kimi /opt/bin/kimi`），也可以传入空值禁用对应的 Agent（例如 `--kimi=""`）。运行 `srcode serve --help` 可查看全部参数。

SR Code 优先从 Agent 的原生会话记录发现对话。对于 OpenCode 2 和 Antigravity，SR Code 会在数据目录中维护本地对话副本。找不到 Claude Code、Codex、pi 或 dsh 的可执行文件时，已有记录仍可只读查看，该 Agent 不会出现在 **New session** 中。各个 Agent 提供的模型选择、权限交互、历史记录和额度信息有所不同。

| Agent | 接入方式 |
| --- | --- |
| Claude Code | 调用 `claude`，通过流式 JSON 接收输出。从 `~/.claude/projects` 发现会话。 |
| Codex | 使用 `codex app-server`，读取 `~/.codex/sessions` 及其同级目录 `archived_sessions`。 |
| Kimi Code 2.x | 自动识别支持 `acp` 的 `kimi` 2.x，读取 `$KIMI_CODE_HOME/sessions`，默认目录为 `~/.kimi-code/sessions`。 |
| DeepSeek Harness | 通过 ACP 驱动 `dsh`，读取 `$DSH_HOME/sessions`，默认为 `~/.dsh/sessions`。若会话已在 dsh Web 中打开，请先在那里关闭该会话。 |
| OpenCode 2 | 在 PATH 中检测 `opencode2`，通过其后台服务 API 在统一会话界面中交互。 |
| Antigravity | 在 PATH 中检测 `agy`，通过 ACP 加载和运行会话。 |
| Kiro | 需要 `kiro-cli` 和 `~/.kiro/sessions`，也可以恢复其 `cli/` 子目录中的旧版会话。 |
| pi | 通过 RPC 驱动 `pi`，默认会话目录为 `~/.pi/agent/sessions`。 |

dsh 和 Kimi 的可选原生网页界面分别使用端口 `7781` 和 `7783`，可用 `--dsh-port 0` 或 `--kimi-port 0` 单独关闭。启用 Kimi Web 时，新会话的首轮对话和后台任务结束后，SR Code 会请求 Kimi 将该会话显示在原生网页和 CLI 中。

## 远程访问

能操作这个页面的人也能以服务用户的身份在主机上执行命令。建议保留默认的本机监听地址，在接入隧道前设置密码。先停止本地服务，然后在构建目录运行下面的命令。

```sh
./srcode set-password
./srcode serve
```

如果自定义了 `--data-dir`，两条命令要使用同一个目录。直接监听非回环地址时程序会要求设置密码，隧道转发到回环地址时不会触发这项检查。参阅[远程访问指南](docs/remote-access.md)配置 Tailscale 或 Cloudflare Tunnel。还可以在 **Settings → Two-factor auth** 中启用双因素认证。

## Android

原生 Kotlin Android App 支持多服务器切换、独立登录、聊天和权限处理。会话按工作区分组，同一工作区的所有 Agent 按会话最近活跃时间统一排序。点图钉可置顶或取消置顶，点目录名可折叠或展开，点旁边的 **+** 可在该目录新建会话。网页和安卓分别保存置顶记录，安卓按服务器区分。折叠屏展开后可[并排查看会话列表和聊天](docs/images/android-unfolded.png)，折叠后保留当前对话和草稿。

首页顶部可按状态筛选，点文件夹图标可快速跳到工作区。底部的 **New chat** 用于新建会话，左右滑动可选择 Agent，再选择模型。折叠屏展开后，应用会根据可用宽度和系统字号决定是否默认分栏。点聊天页左上角的分栏图标可以收起或恢复侧栏。

点聊天页顶部的放大镜定位已加载的消息，或点 **Search all** 搜索完整记录。Agent 的操作默认折叠在回复下方，点步骤数可查看详细输出。有补丁时，点 **Review** 勾选改动行并加入草稿。

会话列表显示状态和草稿。左滑会话可显示归档或恢复按钮，点按后生效。点会话右侧的 **…** 或长按会话，可以归档、删除或修改审批模式。在底部的 **Archived** 里可以恢复归档的会话。确认删除会停止当前任务，并永久移除该会话和子 Agent 的记录。

新建会话和继续聊天都支持一次选多张图片，也可以分批追加。点缩略图预览或替换，点 **×** 移除单张。发送失败时保留草稿和已选图片。发出的图片可以在聊天记录中直接预览，点击可放大。

![原生 Android 会话列表](docs/images/android-sessions.png)

查看 [Android 使用与构建指南](android/README.md)，了解界面展示、APK 构建安装和服务器配置。支持 Android 8.0 及以上版本。

## 配置与开发

- 运行 `./srcode serve --help` 查看全部参数。认证信息、附件和会话偏好默认保存在 `$XDG_DATA_HOME/usher` 或 `~/.local/share/usher`。
- 默认启用 `show_image` 图片工具。SR Code 为托管的 Claude Code、Codex、Kimi Code、DeepSeek Harness、Antigravity 和 Kiro 会话传入 MCP 服务，实际可用性取决于各客户端的 MCP 支持。Pi 使用原生扩展。
- OpenCode 2 按工作目录共享运行时 MCP 服务。同目录的其他会话也能看到 `srcode`。最后一个任务结束后，SR Code 会移除自己的临时注册，保留原有同名服务。使用 `./srcode serve --disable-srcode-tools` 可关闭所有 agent 的内置工具注册。
- Mermaid 图表由本地的 [Pele](internal/web/static/vendor/pele.LICENSE) 按需渲染。点按图表可放大，切换到 Raw 可查看源码。
- 如果启动时报 `no backend found`，请对照上表检查服务用户的 PATH 和会话目录。找不到较早的会话时，可以查看归档，或用 `--auto-archive-days 0` 关闭默认的七天自动归档筛选。
- 需要后台运行时，参考 [Linux systemd 用户服务](docs/srcode.service) 或 [macOS LaunchAgent](docs/io.github.srstack.srcode.plist)，按实际环境调整程序路径、PATH 和 Agent 参数。
- 在[主聊天](http://127.0.0.1:7777/#/chat)输入 `/help`，查看 `/list`、`/search`、`/send` 等路由命令。具体任务由目标会话处理。如需自然语言路由，请同时设置 `--agent-mode llm` 和 `--llm-model`，通过 `--llm-base-url` 和 `--llm-api-key-env` 指定兼容 OpenAI 的服务地址和密钥环境变量名。
- 如需在聊天软件里跟进会话，请查看 `./srcode serve --help` 中的 Telegram 参数，或用 `make build lark` 构建主程序和飞书插件。按[飞书插件文档](plugins/lark/README.md#start-with-sr-code)配置环境变量后，插件会随 SR Code 自动启动和停止。
- `make build` 构建 [Vue 和 TDesign 组件](frontend/)，连同[浏览器端代码](internal/web/static/)一起嵌入 Go 程序。`make check` 运行 Go 静态检查和测试。更多构建目标见 [Makefile](Makefile)。

## 项目来源与许可

SR Code 从 [nexustar/usher](https://github.com/nexustar/usher) 分支而来，目前独立维护，沿用原有 Go 模块路径。项目使用 [MIT 许可证](LICENSE)。
