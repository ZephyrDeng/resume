# resume

[English](README.md)

按关键词找回本机的 Claude Code、Codex、pi、Antigravity（agy）会话，并回到原来的 git 工作树继续；工作树删了也能重建。

```bash
resume                 # 最近的会话
resume 结账页 白屏      # 匹配标题、路径、分支和对话正文
```

在终端里会打开选择器，回车就在当前终端恢复。agent 和脚本用 `--json`，不会遇到选择器。

- 单个二进制，自带 SQLite 和 fzf，支持 macOS 和 Linux。
- 全部在本机完成。只有打开 [Jev 重排](#可选jev-重排) 才会向外发送内容。
- 记错个别词也能找到，支持中文、日文和韩文。

## 安装

```bash
mkdir -p ~/.local/bin && curl -fsSL "https://github.com/ZephyrDeng/resume/releases/latest/download/resume_$(uname -s)_$(uname -m).tar.gz" | tar -xz -C ~/.local/bin resume
```

确认 `~/.local/bin` 在 `PATH` 里。更新时再运行一次即可。装了 Go 的话，也可以用 `go install github.com/ZephyrDeng/resume@latest`。

macOS 版没有做苹果公证。用上面的命令安装不受影响；用浏览器下载的会被拦下，先运行 `xattr -d com.apple.quarantine resume`。

首次运行要建索引，在 Apple M4 上 2200 个编程会话约 5 秒；之后每次搜索约 0.1 秒。

## 给 agent 用

```bash
resume --json <关键词…>        # 前 20 条，JSON 数组；没有结果是 []
resume --show <id> [关键词…]   # 分支、恢复方式、命中原文、最近几句
resume -o <id>…                # 在 Rex 新窗口恢复
```

每条结果有 `id`、`agent`、`state`（`ready`、`running`、`dir_deleted`、`archived`）、`time`、`title`、`cwd`、`branch`、`file`、`excerpts`。正在执行命令的那个会话不会列出来，因为它总是包含刚搜过的词。

内置的 [`resume-session`](skills/resume-session/SKILL.md) skill 会教 agent 走完这个流程：

```bash
npx skills add ZephyrDeng/resume             # Claude Code、Codex 等
pi install git:github.com/ZephyrDeng/resume  # pi：skill 加下面的分支 hook
resume --skill                               # 或打印出来，自己放到需要的位置
```

skill 没有叫 `resume`，因为同名 skill 会顶掉 Claude Code 自带的 `/resume`。

## 恢复时做什么

1. 目录还在：在该目录运行 agent 自己的恢复命令。
2. 工作树已删：按原路径从分支重建，分支没了就用记下的提交。两样都没有时在主仓打开，主仓也找不到就在家目录打开。
3. 正在 [Rex](https://www.superlogical.com/rex/docs) 里跑：聚焦到那个 pane。

Rex 是可选的，没装时不能用 `-o`、多选和「在跑」标记。能识别 `.claude/worktrees`、`.worktrees`、`.rex-worktrees`、`orca/workspaces` 下的工作树。

claude 会话最后处于跳过权限模式时，恢复会带上 `--dangerously-skip-permissions`。

### pi 和 agy 的分支 hook

Claude Code 和 Codex 会在会话文件里记分支，pi 和 agy 不记，所以要靠一个小 hook 记下来。pi 用上面的 `pi install` 就带上了。agy 在 `~/.gemini/config/hooks.json` 里加：

```json
"resume": {
  "SessionStart": [{ "type": "command", "command": "resume --hook", "timeout": 5 }],
  "Stop": [{ "type": "command", "command": "resume --hook", "timeout": 5 }]
}
```

## 怎么排序

1. 标题、路径、分支里出现了全部词的排最前，按最近活动。
2. 其余按相关度（BM25）排，正文切成约 600 字一段来打分。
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

只有一个词时不调用，按 Ctrl-R 除外。报错或超过 3 秒就沿用本地排序，并说明原因。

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
| **resume** | 原问句 | **29.4%** | **50.6%** | **58.5%** | **163 ms** |
| [fast-resume](https://github.com/angristan/fast-resume) 2.17.0 | 原问句 | 20.0% | 40.6% | 52.1% | 489 ms |
| 标准 BM25 | 原问句 | 25.5% | 47.4% | 56.0% | – |
| **resume** | 3 个词 | **22.6%** | **44.9%** | **53.2%** | **135 ms** |
| fast-resume 2.17.0 | 3 个词 | 18.5% | 37.4% | 44.7% | 463 ms |
| 标准 BM25 | 3 个词 | 22.3% | 40.6% | 51.3% | – |

按论文的做法，每题只在自己的约 48 个会话里找时，三者很接近：原问句的前 5 命中率依次是 95.7%、94.7%、96.8%。

2026-12-24 在 2019 款 MacBook Pro（Intel i9-9880H）上测得，没有用 Jev，全程断网。耗时是整条命令的时间，包括检查有没有新会话。数据是英文日常聊天，不是编程会话，所以只适合用来比较工具。论文里的检索成绩用的是更大的一版数据，不能直接对比。重跑方法（下载 277 MB，占用约 2 GB 磁盘；加 `-haystack` 跑小范围那组）：

```bash
go run ./bench -dir /tmp/bench -fr "$(which fr)"
```

## 用 resume 还是 fast-resume

[fast-resume](https://github.com/angristan/fast-resume) 做的是同一件事，支持 14 种 agent（resume 是 4 种），还能容忍拼写错误，能按 agent、目录、日期筛选，也能用 Homebrew、Nix、npm 安装。它的选择器也更快：在上面那台机器上，列表 37 ms 出现（resume 是 119 ms），每个按键 36 ms（resume 是 69 ms）。

符合下面任意一条，就用 resume：

- **工作树会删掉。** resume 会重建它。目录没了，fast-resume 就恢复不了那个会话（[#87](https://github.com/angristan/fast-resume/issues/87)）。
- **用中文搜。** 在作者自己的 2217 个会话里，从以前说过的某句话里取 3 个词去搜：那句话含中文时，前 5 名命中率是 81%，fast-resume 是 31%；纯英文时是 25% 和 20%。
- **在 Rex 里工作。** 正在运行的会话会直接切过去，不会重复打开。
- **老会话归档到了别处。** 移到其他硬盘的会话照样搜得到，压缩过的也行。

## 文件

| 路径 | 内容 |
|---|---|
| `~/.cache/resume/` | 索引，含对话正文，只有你能读。可以删，会自动重建。 |
| `~/.local/share/resume/notes.db` | 记下的分支和提交，无法重建。 |

老会话移到别处时，把 `RESUME_ARCHIVE` 设为那个目录：里面按原样放 `codex/`、`pi/` 子目录（`.jsonl` 或 `.jsonl.zst`）和一个 `MANIFEST.tsv`。这个文件变了才会重新扫描；恢复归档会话时会先拷回原位置。

## 边界

- 只能搜到你输入的话和 agent 的回复。工具输出、注入的上下文、子 agent、无头调用（`claude -p`、`codex exec`）都不收录。
- 各家的会话格式没有公开文档，agent 升级后可能变化。

## 开发

```bash
go test ./...   # 用临时 HOME 和假的 agent
```

MIT 许可。基于 [fzf](https://github.com/junegunn/fzf) 和 [modernc.org/sqlite](https://gitlab.com/cznic/sqlite)。独立项目，与文中提到的 agent 和服务没有隶属关系。
