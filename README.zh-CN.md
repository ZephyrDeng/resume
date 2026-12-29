# resume

[English](README.md)

按关键词找回本机编程 agent 的历史会话，并回到原来的 git 工作树继续；工作树删了也能重建。支持 Claude Code、Codex、Cursor、Copilot 等 14 种 agent。

```bash
resume onboard         # 交互式配置引导
resume                 # 最近的会话
resume 登录页 白屏      # 匹配标题、路径、分支和对话正文
```

打开 `resume onboard` 就能看到这台电脑上哪些功能已经能用。用 ↑↓ 或数字定位，回车进入，Esc 返回。归档、分支和窗口管理在「更多设置」里。在「找回会话」按回车直接打开本机搜索。按 → 看其他找法，选好示例后按回车搜索，或按 C 退出并把命令留在终端。修改设置时，选好后按回车保存，Esc 返回或退出。搜索同名关键词用 `resume -- onboard`。

选了本机 Ollama 后，面板会检查本机服务和模型列表。模型用不了时，仍可用历史和收藏联想。在「输入联想」按 R 可重新检查。启用 Jev 后，可在「搜索排序」里选「测试 Jev 排序」，按回车发送两段虚构对话，可能收费。

自己查近 7 天的会话清单，在项目的 Git 仓库里运行 `resume onboard --week`，或选中「回顾项目」按回车。只在本机查找，最多列出最近 20 条的时间、助手和标题。想让助手总结进展，在「回顾项目」或清单中按 Ctrl-S，查看各助手的安装状态。按 Esc 回到原清单，保留关键词和选中位置。默认只看本机清单。选中未安装的助手，按回车安装回顾技能。Codex 和 Pi 使用 `~/.agents/skills`，Claude Code 默认使用 `~/.claude/skills`，agy 使用 `~/.gemini/config/skills`。在项目目录重开助手，问「帮我回顾这个项目最近 7 天的进展和下一步」。Pi 和 agy 的分支记录也能单独开启。已有的技能和分支记录会保留。

搜索排序、输入联想和归档目录存在 `~/.config/resume/settings.json`（权限 `0600`）。在界面里填的 Jev 密钥会以明文保存在这个文件里。终端提供的服务地址和密钥配套使用，留在环境变量里。选「只在本机搜」会停用 Jev 搜索排序和联想。[异步召回](#异步召回可选)单独选择是否使用 Jev。单次本地搜索用 `RESUME_JEV_URL= resume 登录 白屏`。

对助手说「resume onboard」，它会先查当前设置，再按你的目标补齐缺少的部分。搜索和近 7 天清单都能按 Esc 返回上一级。普通文本状态用 `resume onboard </dev/null`。

助手和脚本用 `resume onboard --json` 只读检查。按 `features.<功能>.code` 判断状态，`state` 和 `next` 给人看，`set` 列出可选的设置值。`commands.check` 和 `commands.set` 提供检查和写入的参数列表，写入时将 `<value>` 替换成所选值。用 `skills` 看哪个助手找到了回顾技能。获得授权后，例如用 `resume onboard --set suggest=local --json` 保存并读回结果。`saved` 只列已保存的排序和联想偏好，当前状态以 `features` 为准。`features.suggest.effective` 表示考虑回退后的联想来源，模型能否生成建议还需实际调用。检查会跳过会话、索引和远程请求。首选 Ollama 时会查询本机模型列表。`features.suggest.ollama_cli_found` 表示能否在 PATH 中找到命令，`ollama_installation` 区分命令行程序（`cli`）、macOS 常用应用目录中的应用（`app`）和未检测到安装（`not_found`）。自定义安装位置可能漏检。

普通搜索在终端里会打开选择器，回车就在当前终端恢复。agent 和脚本用 `--json`，不会遇到选择器。

- 单个二进制，没有后台服务，不用装别的，支持 macOS 和 Linux。
- [同机基准](docs/validation.md)覆盖 19,195 个会话，包含索引检查和进程启动。
- 搜索和整理默认在本机完成。启用 [Jev 重排](#可选jev-重排) 或[模型命名](#整理本机-rex-窗口)可能把文本发给服务商。
- 记错或拼错个别词也能找到，支持中文、日文和韩文。

## 安装

```bash
brew install ZephyrDeng/tap/resume
```

不用 Homebrew 的话：

```bash
curl -fsSL https://raw.githubusercontent.com/ZephyrDeng/resume/main/install.sh | bash
```

脚本装到 `~/.local/bin`，需要把它加入 `PATH`。也可以用 `go install github.com/ZephyrDeng/resume@latest`。Homebrew 版用 `brew upgrade resume` 升级。从脚本安装换成 Homebrew 时，删掉 `~/.local/bin/resume`，免得先运行到旧的那份。

**更新独立安装**  用 `resume --update check` 查看本机与 GitHub 最新稳定版，`resume --update` 安装新版，`resume --update rollback` 恢复保留的上一版。在终端里运行 `resume --update` 时，下载进度条显示在标准错误流。后台更新或重定向输出时隐藏进度条。只管理 `~/.local/bin`、`~/bin` 和 Go 安装目录（`$GOBIN`、`$GOPATH/bin`、`~/go/bin`）里用户拥有且可写、没有符号链接的稳定版。包管理器安装请用原工具升级。显式设置 `RESUME_AUTO_UPDATE=1` 后，普通搜索会在后台每天最多检查并更新一次，回滚前请关闭该选项。默认不检查。匿名访问 GitHub API 失败时（例如每小时额度用完），如果装了 `gh` 且已登录，会改用它查询最新版本。

更新器通过 HTTPS 拉取官方发布文件，校验 GitHub API 中两个文件的 SHA-256 摘要、`checksums.txt`、Go 模块、版本及平台，再做同目录原子替换。初次安装脚本仅核对校验和。这些信息来自同一个 GitHub 仓库，无法防范发布者账户失陷，也不提供独立签名。

macOS 版没有做苹果公证。用上面的命令安装不受影响；用浏览器下载的会被拦下，先运行 `xattr -d com.apple.quarantine resume`。

首次运行要建索引，在 Apple M4 上 5500 个编程会话约 12 秒；之后每次搜索约 0.02 秒。

## 选择器

「会话」页列出对话，「工作树」页列出检出目录，没有会话的也在里面，回车可以看某个工作树里的会话。在项目目录里打开选择器时，先列这个项目的会话，目录名加粗。两页里 `◆` 都是主仓，绿色 `⎇` 是工作树，红色 `⎇` 是已删、可以重建的工作树。

| 按键 | 作用 |
|---|---|
| 回车 | 在当前终端恢复；会话正在跑就切过去 |
| Ctrl-O | 在新窗口或标签页恢复，选择器留着，可以接着挑；会话正在跑就切过去 |
| Tab | 多选，再按回车，每个会话各开一个窗口 |
| Ctrl-Y | 进入联想，↑↓ 选择，Tab 接受，Esc 取消 |
| Ctrl-T | 会话 / 工作树 |
| Shift-Tab | 换下一种 agent |
| Ctrl-R | [Jev 重排](#可选jev-重排)，配置后可用 |
| Shift-↑ Shift-↓ | 滚动预览 |

标签页、agent、每一行都可以用鼠标点。标记 `●` 是正在跑，`▪` 是已归档，`✗` 是目录已删。

标题、路径、分支、命中片段和最近对话里会突出关键词。下划线和「近似」栏显示输入词与命中原词，语义栏单独标出 Jev 分数。设置 `RESUME_JEV_EVIDENCE=1` 后会再让 Jev 从已提供的原文中选一句，可能增加用量。只有能在同一候选原文里核对的片段才会显示为引文。概率只用于排序。

[深色](docs/screens/normal.png) · [浅色](docs/screens/light.png) · [无色](docs/screens/plain.png) · [标识来源与许可](docs/identity.md)。Rex、Ghostty、kitty、iTerm2 和 WezTerm 支持在筛选栏、列表和预览中显示 14 种 agent 的内置图标。其他终端、tmux、GNU Screen 以及设置了 `NO_COLOR` 或 `RESUME_ASCII=1` 的环境使用文字标记。

### 筛选条件

直接写在关键词里，选择器和 `--json` 都认：

```text
agent:claude,codex   -agent:pi    agent:!pi       名字可以只写开头
dir:backend          dir:backend,!test            目录路径里的文字
branch:fix/login     branch:feat,!wip
tool:bash            type:tool git checkout
date:today  yesterday  week  month  <2d  >1w      单位 m h d w mo y
```

`branch:` 对已记录的分支做不分大小写的子串匹配。`tool:bash 登录` 在有匹配调用的会话里搜「登录」，`type:tool git checkout` 只查操作字段，同一会话内可跨调用匹配。工具输出不会进入该字段。每个会话最多记录 32 KiB 工具名及经过筛选的命令、路径等参数。脱敏可能遗漏，分享摘录前请复查。升级后首次运行会自动重建文字索引。

### 补全、联想与收藏

```bash
source <(resume --completion bash)
source <(resume --completion zsh)    # after compinit
resume --completion fish | source

resume --saved save fixes agent:codex branch:fix date:today
resume --saved list
resume --saved edit fixes branch:fix date:week
resume --saved run fixes --json
resume --saved delete fixes
```

按当前 shell 选择一条补全命令，生成的静态脚本不扫描历史。只有显式收藏才把条件写到 `~/.local/share/resume/searches.json`。不保存搜索结果。重跑时使用最新索引，重新解析相对日期。

选择器按 Ctrl-Y 会从收藏、索引词典、项目、分支和常用条件生成建议，按 Tab 才填入。平时 Tab 仍然多选。可选 `RESUME_SUGGEST=gemma4` 使用本机 Ollama 的 `gemma4:e4b` 补全当前输入，或设为 `jev` 让已配置的 Jev 按当前输入给内置候选排序。联想请求不附带本地词典或收藏。启用 Jev 后，当前输入可能出机并产生费用。常规 Jev 搜索重排另按下文设置发送摘录。

### 图片搜索

```bash
resume --images --json --session 019a
resume --images --ocr invoice
resume --images --similar ./example.png
resume --images --describe --semantic "flowchart"
```

独立扫描只在 `--images` 下运行。按本机引用、来源、哈希、文字或描述查找，最多列出 200 个附件位置。缺失或远程引用只显示占位。可用图片保留来源会话、消息、文件与位置。用 `--refresh` 重新扫描。独立缓存位于 `~/.cache/resume/images/`，含可搜索的 OCR 和描述，可删除。

`--similar` 比较画面结构和平均颜色。`--ocr` 需要 Tesseract 及语言包，例如 `RESUME_OCR_LANG=chi_sim+eng`。`--describe` 显式请求本机 Ollama 的 Gemma 4 生成描述，`--semantic` 用本机 `embeddinggemma` 比较描述或 OCR 与查询的向量。不会自动下载模型，也不上传图片。详见[格式与限制](docs/sources.md)。

## 支持的 agent

Claude Code、Codex、pi、Antigravity（agy）、Cursor CLI、Grok、Copilot CLI、VS Code 里的 Copilot、OpenCode、Crush、Kimi、Hermes、Vibe、fx。

Claude Code、Codex、pi、agy、Cursor、Grok、Crush、VS Code 里的 Copilot 用真实会话核对过读取结果。其余 6 种参照 fast-resume 的解析方式编写，只用测试文件验证过；读错了请提 issue。VS Code 没有打开某个聊天的命令，所以只会打开它的目录。

## 给 agent 用

```bash
resume --json <关键词…>        # 前 20 条，JSON 数组；没有结果是 []
resume --show <id> [关键词…]   # 分支、恢复方式、命中原文、最近几句
resume -o <id>…                # 在新的终端窗口恢复
```

每条结果有 `kind`（`session` 是会话，`worktree` 是还没有会话的工作树）、`id`、`agent`、`state`（`ready`、`running`、`dir_deleted`、`archived`）、`time`、`title`、`cwd`、`branch`、`file`、`excerpts`。正在执行命令的那个会话不会列出来，因为它总是包含刚搜过的词。

### 项目回顾与 JSON 稳定契约

```bash
resume --json project:. 'date:<7d' --limit 20 --offset 0 --metadata-only
resume --json "project:$PWD" agent:codex,pi --all --metadata-only
resume --json project:. --include-subagents SQLite
resume --show ID --json --role user
resume --show ID --json --context 3 SQLite
```

把 `project:.` 或 `project:<路径>` 作为独立参数放在 `--` 之前。它在排名前筛选，可与日期、agent、分支和关键词组合。共用 Git 公共目录的工作树、规范化后 origin 相同的 clone 会归入同一项目。SSH 和 HTTPS 地址可互相匹配。项目标识会去掉远程地址中的登录信息、查询参数和片段。仅路径相似或共享提交不足以认定归属。

首次索引或 hook 会把会话归属记入 `~/.local/share/resume/notes.db`。Codex 还可提供 `repository_url`。已记录的工作树删除后仍能查到历史会话，原路径被其他仓库复用时保留原归属。证据不足的旧会话会被排除，可用 `dir:` 按目录子串扩大搜索范围。找到历史记录后，能否重建工作树还取决于分支或提交记录。

- 上述字段名和类型保持兼容，忽略新增字段。`excerpts` 是字符串数组，其余字段是字符串，`time` 为 RFC 3339，未记录的分支等用空串。每条结果最多两段摘录，每段正文最多 160 字符。只用筛选条件时摘录通常为空数组。
- 项目命中另有 `project_evidence`，值为 `git_common_dir`、`origin` 或 `recorded_session`。`--include-subagents` 额外列出可识别的 Claude Code、Codex、Pi 子会话，标记为 `subagent: true`。查看详情时也要加这个选项。子会话按需单独建索引，仅供查证。
- 这些扩展查询只列会话，跳过 Jev。`--metadata-only` 省略 `excerpts` 和可能引用首条输入的 `title`。路径和分支名仍可能敏感。`--all` 返回完整数组。`--limit N` 接受正整数，返回 `{"total":45,"items":[…]}`，可加从零开始的 `--offset M`。翻页期间保持查询、时间范围和索引不变，候选集变化后从头查询。
- Claude Code、Codex 和 Pi 支持 `--show ID --json`，按原文顺序返回消息数组。每条含字符串 `role`、`text`、`file`、可选时间字符串 `time` 和从 1 开始的整数行号 `line`。正文上限 2000 字符，截断时有 `truncated: true`。先按 `--role user|assistant|tool` 筛选，再取最后 50 条。提供短语时取首次字面命中及前后各 `--context N` 条（0 到 20，默认 0），未命中返回 `[]`。工具输出需显式加 `--include-tools`。

**隐私提醒** 远程 agent 生成回顾时可能将内容发给模型服务商，分享前请在本机检查路径、消息和工具输出并脱敏。agent 会自行核对 Git、PR 和 issue，按主题列出进展和会话 ID，方便查证和恢复。

在当前编程助手中说「recall 本项目最近一周」或「tldr」可看一到三句进展，说「recap」可按主题查看依据和下一步。Skill 在授权范围内优先用当前宿主的轻量模型起草一次。例如，在 Pi 回顾 Claude Code 的历史时只使用 Pi。主会话核对来源并附上会话 ID。额外调用可能计费。没有合适的模型或权限时，主会话直接整理。普通搜索和恢复跳过摘要。

用以下命令安装或查看内置的 [`resume-context`](skills/resume-context/SKILL.md) skill。

```bash
npx skills add ZephyrDeng/resume             # Claude Code、Codex 等
pi install git:github.com/ZephyrDeng/resume  # pi：skill 加下面的 hook
resume --skill                               # 或打印出来，自己放到需要的位置
```

装好后可以说「用 resume-context 回顾本项目最近一周的进展」。这个名称也保留了 Claude Code 自带的 `/resume` 命令。

### 异步召回（可选）

`resume --recall` 在用户发言后检索本机所有可搜索的历史会话，包含其他项目和已配置的归档。比如只说「quartz」时线索不足，随后读取 `rainstorm.go`，这两个词同时出现在一段旧对话里，就有机会找回当时的决定。检索会跳过当前会话、隐藏任务和工具输出。

确认 `resume --help` 列出了 `--recall`。把下面两项合并进 [Codex](https://developers.openai.com/codex/hooks/) 的 `~/.codex/hooks.json` 或 [Claude Code](https://code.claude.com/docs/en/hooks) 的 `~/.claude/settings.json`，保留已有的 hook。宿主找不到命令时把 `resume` 换成可执行文件的绝对路径。Codex 中用 `/hooks` 审核并信任新增项。移除这两项即可关闭。

```json
{
  "hooks": {
    "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "resume --recall", "async": true}]}],
    "PostToolUse": [{"hooks": [{"type": "command", "command": "resume --recall", "async": true}]}]
  }
}
```

宿主在后台启动命令，通过标准输入传入事件 JSON。新输入只有一个可用关键词时，补看上一条用户输入。工具执行后，用当前会话最近的用户输入和经过筛查的文件名、命令等参数补查。至少两个不同的词在同一段原文中命中，覆盖本次输入至少六成的候选词，并且能区分来源时，才返回 `hookSpecificOutput.additionalContext`。弱匹配、来源有歧义或重复时返回 `{}`。宿主在后续模型请求中加入结果，本轮可能已结束。

每轮最多一条，含来源 agent、会话 ID、最后活跃日期、原文摘录和可选的同轮回复，各最多 200 字。把摘录视为待核对的历史资料，可用 `resume --show ID` 查证。**启用后，跨项目摘录可能随宿主请求发给模型服务商，敏感信息过滤可能遗漏。**

#### 让 Jev 区分相近的历史（可选）

1. 对助手说「帮我配置 Jev token，用于实时记忆」。助手用 `resume onboard --json` 检查地址和密钥状态。缺少官方密钥时，在 [TypeSafe 控制台](https://console.typesafe.ai/) 创建 API key，运行 `resume onboard --jev-key`，只在本机隐藏输入框粘贴。避免把密钥发给助手或写进 hook。自定义网关在 `resume onboard` 的「搜索排序」中配置。
2. 助手复查 `jev_configured` 和 `jev_key_configured`。两项为真表示已配置，保存时跳过联网验证。`jev_source` 显示来源。由环境提供时，给启动宿主的环境配对设置 `RESUME_JEV_URL` 和 `RESUME_JEV_KEY`。
3. 同意发送摘录和可能的费用后，将上面两条命令改为 `resume --recall --jev`。它独立于搜索排序偏好。移除 `--jev` 恢复本地召回。显式设置空的 `RESUME_JEV_URL` 也能停用 Jev。

只有多个合格候选难以区分时，才会发送当前请求的前 200 字、最多 80 字补充关键词和最多 5 个候选（每条最多 150 字原文和 80 字回复）。每轮至多一次 [Choice 请求](https://docs.typesafe.ai/primitives/choice)。只有所选候选的概率达到 0.90 才返回本机原文。放弃选择、缺密钥、低分或超时均保持静默。去重目录 `~/.cache/resume/recall/` 只保存最近 16 次召回和 Jev 请求的指纹。没有轮次 ID 时按用户输入去重，相同输入可能被合并。

## 恢复时做什么

1. 目录还在：在该目录运行 agent 自己的恢复命令。
2. 工作树已删：按原路径从分支重建，分支没了就用记下的提交。两样都没有时在主仓打开，主仓也找不到就在家目录打开。
3. 会话正在跑：切到那个窗口，不会重复打开。

能识别 `.claude/worktrees`、`.worktrees`、`.rex-worktrees`、`orca/workspaces` 下的工作树。

哪些会话在跑是从系统进程表看出来的，终端不用做任何设置。切换窗口和开新窗口支持这些终端：

| 终端 | 要求 |
|---|---|
| [Rex](https://www.superlogical.com/rex/docs)、tmux、WezTerm | 无 |
| Ghostty 1.4+、iTerm2、Terminal.app | macOS 会问一次是否允许控制这个 App |
| kitty | 在 `kitty.conf` 里打开 `allow_remote_control` 和 `listen_on` |

Rex 和 tmux 做过真实测试，其余只用模拟命令测过。在别的终端里，装了 Rex 就开到 Rex 里；没装的话，回车照样能在当前窗口恢复，遇到正在跑的会话，会告诉你它在哪个终端、哪个进程、哪个 tty。

Claude Code、Cursor、Vibe 的会话最后处于跳过权限确认的模式时，恢复后仍是这个模式。

### pi 和 agy 的 hook

Claude Code 和 Codex 会在会话文件里记分支，pi 和 agy 不记，所以要靠一个小 hook 记下来。它还会记下哪个进程在跑哪个会话，供看不出 id 的 agent 使用。pi 用上面的 `pi install` 就带上了。agy 在 `~/.gemini/config/hooks.json` 里加：

```json
"resume": {
  "SessionStart": [{ "type": "command", "command": "resume --hook", "timeout": 5 }],
  "Stop": [{ "type": "command", "command": "resume --hook", "timeout": 5 }]
}
```

## 整理本机 Rex 窗口

`resume --rename` 默认预览会话和窗口的新名称及按项目归并的方案。`apply` 执行一次，`watch` 启动时立即执行，之后持续整理。默认整理当前所在的终端，本节的 Rex 用法请在 Rex 里运行，或加 `--terminal rex`。需要已运行的本机 Rex server，CLI 需支持 `rex do` 和 JSON 事件。搜索、恢复和 hook 独立运行。

```bash
resume --rename                       # 预览全部本机会话
resume --rename apply                 # 执行一次并读回核对
resume --rename new -c "$PWD" --window "登录修复" -- codex
resume --rename watch --interval 60   # 前台监听，Ctrl+C 停止
resume --rename watch --model haiku   # 可选，异步补名
```

`new` 输出完整会话 ID，在 Git 仓库外用 `--name` 指定会话名。

**只改名** 时先用 `resume --rename --rename-only` 预览，再执行 `resume --rename apply --rename-only`，完全跳过迁移及清理。默认 Rex 会改名、把空闲来源的窗口迁到同一主仓的优先目标，并检查迁空的来源。用 `resume --rename --cleanup-only --verbose` 单独检查现有空会话，不迁移或改名。可分别用 `--labels=false`、`--move=false`、`--cleanup=false` 关闭。迁移前核对版本、目标和各分屏的进程、目录及忙闲。既有进程的 `REX_SESSION` 不会改变。Rex 1.0.1 缺少带条件的原子删除，即便空会话也保留，明确报告原因。独立分屏始终保留。

执行报告逐项列出原名、新名、迁移来源与目标。只把收到确认且独立读回一致的操作计入成功，部分成功或无法确认时会报错。零变更按原因汇总，`--verbose` 列出各 ID。默认保护用 `new` 显式命名和观察到的手动修改。首次见到的两个小写英文单词以短横线相连的名称仍可能被识别为 Rex 随机名，请先检查预览。

**一次性覆盖手工标题**。用 `resume --rename --force --rename-only` 预览目标终端里所有符合条件的会话、窗口或标签页，再用 `resume --rename apply --force --rename-only` 执行。手工命名的 Rex 会话改名后仍单独保留。省略 `--rename-only` 时，其他 Rex 会话仍可能迁移窗口。强制改名期间若提示 Rex 布局或标题已变化，请重新预览。`--force` 不能与 `watch`、`new`、`--labels=false` 或 `--cleanup-only` 同用。

### 其他终端

在 Ghostty 等终端里直接运行 `resume --rename` 预览，`resume --rename apply` 执行，也支持 `watch`。认不出当前终端，或用了 `new`、`--model`、`--cleanup-only`、`--labels=false` 这些只有 Rex 支持的用法时，默认用 Rex。要整理别的终端，加 `--terminal wezterm` 指定。可选 `rex`、`wezterm`、`tmux`、`kitty`、`ghostty`、`iterm2`、`terminal`，仅改项目标题，不迁移或清理。tmux 要显式加 `--take-over-tmux`，改名会关闭原生自动命名。kitty 依赖用户已有的远程控制授权。macOS 需要相应自动化权限，iTerm2 需要 Python API。不会自动开启权限。见[验证范围](docs/validation.md)。

### Rex 命名选项

整理提示和选择器一样使用中文。下面的 `language` 控制生成的名称。会话按项目命名，窗口优先复用可用的原生会话名和终端标题。默认只在本地用关键词、项目名或 agent 名补足缺失的窗口标题。

```sh
resume --rename --rename-only --verbose        # 本地查看下一批能用模型补名的窗口数
resume --rename --rename-only --model haiku    # 用 Claude Code 预览
resume --rename apply --rename-only --model haiku
pi --list-models                              # 也可将 haiku 换成 pi:提供方/模型ID
```

只有显式加 `--model` 才会调用模型。模型只处理缺少可用标题、有可核对且通过筛查的短请求的窗口。没有合格请求时会提示跳过。预览和执行会分别请求模型，可能产生两次费用，标题也可能不同。每批向所选 CLI 发送最多 12 条已核对的 8–180 字单行请求，筛查可能遗漏敏感信息。单次命令等待一批结果，超时 20 秒。

在 `--model` 命令中加 `--force` 也会刷新已缓存的标题。同一条请求已有的模型标题会保留到收到有效新标题为止。候选超过 12 个时会显示剩余数量，重复同一条 `apply` 命令可按窗口 ID 顺序继续。只有执行成功且至少采纳一个模型标题才会推进批次。预览保持当前进度。

监听时先执行本地整理，模型返回后重新核对窗口、标签和请求。执行时把标签摘要、成功补名的请求摘要和强制刷新时下一批的起始窗口 ID 写入 `~/.local/state/rex-rename/labels.json`，预览不保存结果。失败后可以再次执行，监听期间会避免对同一请求循环重试。

可选配置 `~/.config/resume/organize.json` 只在整理时读取。

```json
{
  "language": "native",
  "aliases": {"example-api": "Example", "example-web": "Example"},
  "exclude": ["shared"],
  "conflict": ["Example"],
  "keywords": [{"pattern": "code review", "label": "Code review"}]
}
```

`native` 沿用原生标题语言和仓库原名，`zh` 使用中文标签，`en` 要求模型用英文。给同一父目录下的仓库配置相同别名可将其归为一个项目，键为小写仓库名或规范化绝对路径。共享目录可按名称或绝对路径排除。窗口标签含其他项目的冲突词时保留整个会话。关键词按配置顺序匹配，使用忽略大小写的 Go 正则表达式。

## 怎么排序

1. 标题、路径、分支里出现了全部词的排最前，按最近活动。
2. 其余按相关度（BM25）排，正文切成约 600 字一段来打分。几乎没出现过的词会当成拼写错误，换成最接近的词（差一个字母；8 个字母以上可以差两个）。
3. 只有一个词时没有相关度可比，字面命中的按最近活动排。

选择器里凡是按最近活动排的地方，都先列当前项目的会话：刚打开时的列表，以及命中程度相同的结果。别处命中更准的仍然在前，BM25 的顺序不变。同一个仓库和它的全部工作树（包括已删的）算一个项目；不在 Git 仓库里时，当前目录和它下面算一个项目。在家目录打开时只按最近活动排。`--json` 和重定向的输出不看当前目录，用 `dir:` 按路径筛选，或用 `--json project:.` 按 Git 项目筛选。

### 可选：Jev 重排

[Jev](https://docs.typesafe.ai) 可以从本地前 40 条里判断哪条最像要找的：

```bash
export RESUME_JEV_URL=https://api.typesafe.ai   # 或兼容的网关
export RESUME_JEV_KEY=…
export RESUME_JEV_MODEL=jev-latest              # 默认值
export RESUME_JEV_DELAY=300ms                   # 默认值；可写 1s 这样的时间，或 manual
```

选择器先显示本地结果，停止打字达到 `RESUME_JEV_DELAY` 后由 Jev 重排。继续打字、移动光标或勾选会取消这次重排，所以挑选时列表不会变动。在 `resume onboard` 选「按 Ctrl-R 才联网排序（Jev）」后，只有按下 Ctrl-R 才发送排序请求，脚本也只用本机排序。单独设置 `RESUME_JEV_DELAY=manual` 只控制选择器，普通 `--json` 和重定向输出仍可能自动重排。上面的扩展 JSON 模式只查本机。

请求由系统自带的 `curl` 发出。只有一个词时不调用，按 Ctrl-R 除外。报错或超过 3 秒就沿用本地排序，并说明原因。

**打开后会把对话内容发给这个服务**：40 个会话各自的标题、项目目录、日期、开头 140 字和最相关的约 200 字，每次调用约 9000 token。常见格式的密钥和密码会先抹掉，但无法保证全部识别。

用 Jev 1.16 在作者自己的历史会话上测了 161 条查询（索引里去掉了标题）：

| 查询词 | 排第 1 | 进前 5 |
|---|---|---|
| 标题前三个词 | 39% → 51% | 57% → 68% |
| 项目名 + 两个词 | 43% → 60% | 70% → 83% |

## Benchmark

[LongMemEval-S](https://github.com/xiaowu0162/LongMemEval)（ICLR 2025）的每个问题，答案都在过去的某场对话里。评测把全部 19,195 场对话写成 Claude Code 会话文件，让每个工具在临时 HOME 里搜 470 个问题，含答案的会话排进前几名就算找到。「3 个词」只保留问句里最少见的 3 个词，更接近人实际会输入的内容。

| 在全部 19,195 个会话里找 | 查询 | 第 1 名 | 前 5 | 前 10 | 耗时中位数 |
|---|---|---|---|---|---|
| **resume** | 原问句 | **29.4%** | **50.6%** | **58.5%** | **38 ms** |
| [fast-resume](https://github.com/angristan/fast-resume) 2.17.0 | 原问句 | 20.2% | 40.6% | 51.9% | 429 ms |
| 标准 BM25 | 原问句 | 25.5% | 47.4% | 56.0% | – |
| **resume** | 3 个词 | **22.6%** | **44.9%** | **53.2%** | **36 ms** |
| fast-resume 2.17.0 | 3 个词 | 18.7% | 37.4% | 44.7% | 400 ms |
| 标准 BM25 | 3 个词 | 22.3% | 40.6% | 51.3% | – |

搜索时的内存峰值，`resume` 是 58 MB，fast-resume 是 33 MB。选择器里，列表出现约需 15 ms（fast-resume 18 ms），每个按键 7 ms 画完（fast-resume 30 ms）。

按论文的做法，每题只在自己的约 48 个会话里找时，三者很接近：原问句的前 5 命中率依次是 95.7%、94.7%、96.8%。

2026-12-24 在 2019 款 MacBook Pro（Intel i9-9880H）上测得，没有用 Jev，全程断网。两个工具逐题轮流跑。耗时是整条命令的时间，包括检查有没有新会话。数据是英文日常聊天，不是编程会话，所以只适合用来比较工具。论文里的检索成绩用的是更大的一版数据，不能直接对比。重跑方法（下载 277 MB，占用约 2 GB 磁盘；加 `-haystack` 跑小范围那组）：

```bash
go run ./bench -dir /tmp/bench -fr "$(which fr)"
```

## 用 resume 还是 fast-resume

[fast-resume](https://github.com/angristan/fast-resume) 做的是同一件事，支持同样的 14 种 agent，也有拼写容错和筛选条件。它还能用 Nix、npm 安装，`resume` 不行。`resume` 多出这些：

- **速度。** 在上面的评测里，搜索快约 11 倍，选择器里每个按键快约 4 倍。
- **重建已删的工作树。** 目录没了，fast-resume 就恢复不了那个会话（[#87](https://github.com/angristan/fast-resume/issues/87)）。
- **中文搜索。** 在作者自己的 2217 个会话里，从以前说过的某句话里取 3 个词去搜：那句话含中文时，前 5 名命中率是 81%，fast-resume 是 31%；纯英文时是 25% 和 20%。（用 0.3.0 测的。）
- **正在跑的会话。** 会直接切过去，不会重复打开。
- **归档的会话。** 移到其他硬盘的会话照样搜得到，压缩过的也行。

## 文件

| 路径 | 内容 |
|---|---|
| `~/.cache/resume/` | 索引，含对话正文，只有你能读。可以删，会自动重建。 |
| `~/.local/share/resume/notes.db` | 记下的分支和提交，无法重建。 |

老会话移到别处时，把 `RESUME_ARCHIVE` 设为那个目录：里面按原样放 `codex/`、`pi/` 子目录（`.jsonl` 或 `.jsonl.zst`）和一个 `MANIFEST.tsv`。这个文件变了才会重新扫描；恢复归档会话时会先拷回原位置。

## 边界

- 同一个目录里同时跑着两个同种 agent 的会话，又都看不出 id 时，两个都不会标成正在跑。
- 普通文字搜索不收录工具输出。独立工具字段和图片索引只支持[已识别的格式](docs/sources.md)。
- 各家的会话格式没有公开文档，agent 升级后可能变化。

## 开发

```bash
go test ./...   # 用临时 HOME 和假的 agent
./release.sh v1.2.3 说明.md   # 维护者：在本机测试、构建并发布
```

MIT 许可。读取各家的数据库用 [modernc.org/sqlite](https://gitlab.com/cznic/sqlite)。后加的几种 agent 的存放位置和格式参考了 [fast-resume](https://github.com/angristan/fast-resume)（MIT）。独立项目，与文中提到的 agent 和服务没有隶属关系。
