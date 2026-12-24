# resume

[English](README.md)

按关键词找回本机编程 agent 的历史会话，并回到原来的 git 工作树继续；工作树删了也能重建。支持 Claude Code、Codex、Cursor、Copilot 等 14 种 agent。

```bash
resume                 # 最近的会话
resume 结账页 白屏      # 匹配标题、路径、分支和对话正文
```

在终端里会打开选择器，回车就在当前终端恢复。agent 和脚本用 `--json`，不会遇到选择器。

- 单个二进制，没有后台服务，不用装别的，支持 macOS 和 Linux。
- 快：在 1.9 万个会话里搜一次不到 40 ms，刚产生的会话也算在内。见 [Benchmark](#benchmark)。
- 搜索和整理默认在本机完成。启用 [Jev 重排](#可选jev-重排) 或[模型命名](#整理本机-rex-窗口)可能把文本发给服务商。
- 记错或拼错个别词也能找到，支持中文、日文和韩文。

## 安装

```bash
mkdir -p ~/.local/bin && curl -fsSL "https://github.com/ZephyrDeng/resume/releases/latest/download/resume_$(uname -s)_$(uname -m).tar.gz" | tar -xz -C ~/.local/bin resume
```

确认 `~/.local/bin` 在 `PATH` 里。更新时再运行一次即可。装了 Go 的话，也可以用 `go install github.com/ZephyrDeng/resume@latest`。

macOS 版没有做苹果公证。用上面的命令安装不受影响；用浏览器下载的会被拦下，先运行 `xattr -d com.apple.quarantine resume`。

首次运行要建索引，在 Apple M4 上 5500 个编程会话约 12 秒；之后每次搜索约 0.02 秒。

## 选择器

「会话」页列出对话，「工作树」页列出检出目录，没有会话的也在里面，回车可以看某个工作树里的会话。两页里 `◆` 都是主仓，绿色 `⎇` 是工作树，红色 `⎇` 是已删、可以重建的工作树。

| 按键 | 作用 |
|---|---|
| 回车 | 在当前终端恢复；会话正在跑就切过去 |
| Ctrl-O | 在新窗口或标签页恢复 |
| Tab | 多选，再按回车，每个会话各开一个窗口 |
| Ctrl-T | 会话 / 工作树 |
| Shift-Tab | 换下一种 agent |
| Ctrl-R | [Jev 重排](#可选jev-重排)，配置后可用 |
| Shift-↑ Shift-↓ | 滚动预览 |

标签页、agent、每一行都可以用鼠标点。标记 `●` 是正在跑，`▪` 是已归档，`✗` 是目录已删。

### 筛选条件

直接写在关键词里，选择器和 `--json` 都认：

```text
agent:claude,codex   -agent:pi    agent:!pi       名字可以只写开头
dir:backend          dir:backend,!test            目录路径里的文字
date:today  yesterday  week  month  <2d  >1w      单位 m h d w mo y
```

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

内置的 [`resume-session`](skills/resume-session/SKILL.md) skill 会教 agent 走完这个流程：

```bash
npx skills add ZephyrDeng/resume             # Claude Code、Codex 等
pi install git:github.com/ZephyrDeng/resume  # pi：skill 加下面的 hook
resume --skill                               # 或打印出来，自己放到需要的位置
```

skill 没有叫 `resume`，因为同名 skill 会顶掉 Claude Code 自带的 `/resume`。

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

`resume --rename` 默认预览会话和窗口的新名称及按项目归并的方案。`apply` 执行一次，`watch` 启动时立即执行，之后持续整理。需要已运行的本机 Rex server，CLI 需支持 `rex do` 和 JSON 事件。搜索、恢复和 hook 独立运行。

```bash
resume --rename                       # 预览全部本机会话
resume --rename apply                 # 执行一次并读回核对
resume --rename new -c "$PWD" --window "登录修复" -- codex
resume --rename watch --interval 60   # 前台监听，Ctrl+C 停止
resume --rename watch --model haiku   # 可选，异步补名
```

`new` 输出完整会话 ID，在 Git 仓库外用 `--name` 指定会话名。

先看预览。两个小写英文单词用短横线连接的会话名可能被当成随机名。工具会保护 `new` 时明确指定的名称和观察到的手动修改。工作树按 Git 主仓路径分组，跨项目或归属不明的会话保持原状。仅迁移空闲会话的窗口，优先迁入忙碌、窗口较多的同项目会话。已运行进程的 `REX_SESSION` 保留旧值。本轮迁空的源会话经核对无窗口和独立分屏后才会删除。Rex 的检查和删除分两步进行，请避免在清理期间向源会话添加窗口。

优先复用原生会话名和终端标题，缺少标题时用关键词、项目名或 agent 名。只有显式加 `--model haiku` 或 `--model pi:提供方/模型ID` 才会推理，预览也可能产生费用。每批向所选 CLI 发送最多 12 条已核对的 8–180 字单行请求，筛查可能遗漏敏感信息。单次命令等待一批结果，超时 20 秒。监听时先执行本地整理，模型返回后重新核对窗口、标签和请求。执行时把标签及请求摘要写入 `~/.local/state/rex-rename/labels.json`，预览不保存结果。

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

### 可选：Jev 重排

[Jev](https://docs.typesafe.ai) 可以从本地前 40 条里判断哪条最像要找的：

```bash
export RESUME_JEV_URL=https://api.typesafe.ai   # 或兼容的网关
export RESUME_JEV_KEY=…
export RESUME_JEV_MODEL=jev-latest              # 默认值
export RESUME_JEV_DELAY=300ms                   # 默认值；可写 1s 这样的时间，或 manual
```

选择器先显示本地结果，停止打字达到 `RESUME_JEV_DELAY` 后由 Jev 重排。继续打字、移动光标或勾选会取消这次重排，所以挑选时列表不会变动。设为 `manual` 时只在按 Ctrl-R 后重排。`--json` 和重定向输出每次都会用它。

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

[fast-resume](https://github.com/angristan/fast-resume) 做的是同一件事，支持同样的 14 种 agent，也有拼写容错和筛选条件。它能用 Homebrew、Nix、npm 安装，`resume` 还不行。`resume` 多出这些：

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
- 只能搜到你输入的话和 agent 的回复。工具输出、注入的上下文、子 agent、无头调用（`claude -p`、`codex exec`）都不收录。
- 各家的会话格式没有公开文档，agent 升级后可能变化。

## 开发

```bash
go test ./...   # 用临时 HOME 和假的 agent
```

MIT 许可。读取各家的数据库用 [modernc.org/sqlite](https://gitlab.com/cznic/sqlite)。后加的几种 agent 的存放位置和格式参考了 [fast-resume](https://github.com/angristan/fast-resume)（MIT）。独立项目，与文中提到的 agent 和服务没有隶属关系。
