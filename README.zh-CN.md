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
- 记错个别词也能找到，支持中文。

## 安装

```bash
mkdir -p ~/.local/bin && curl -fsSL "https://github.com/ZephyrDeng/resume/releases/latest/download/resume_$(uname -s)_$(uname -m).tar.gz" | tar -xz -C ~/.local/bin resume
```

确认 `~/.local/bin` 在 `PATH` 里。更新时再运行一次即可。装了 Go 的话，也可以用 `go install github.com/ZephyrDeng/resume@latest`。

macOS 版没有做苹果公证。用上面的命令安装不受影响；用浏览器下载的会被拦下，先运行 `xattr -d com.apple.quarantine resume`。

首次运行要建索引，7000 个会话约 20 秒；之后每次搜索约 0.2 秒。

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
```

搜索词有两个以上，或按 Ctrl-R 时调用，打字过程中不调用。报错或超过 3 秒就沿用本地排序，并说明原因。

**打开后会把对话内容发给这个服务**：40 个会话各自的标题、项目目录、日期、开头 140 字和最相关的约 200 字，每次搜索约 9000 token。常见格式的密钥和密码会先抹掉，但无法保证全部识别。

用 Jev 1.16 在作者自己的历史会话上测了 161 条查询（索引里去掉了标题）：

| 查询词 | 排第 1 | 进前 5 |
|---|---|---|
| 标题前三个词 | 39% → 51% | 57% → 68% |
| 项目名 + 两个词 | 43% → 60% | 70% → 83% |

## 文件

| 路径 | 内容 |
|---|---|
| `~/.cache/resume/index.db` | 索引，含对话正文，只有你能读。可以删，会自动重建。 |
| `~/.local/share/resume/notes.db` | 记下的分支和提交，无法重建。 |

老会话移到别处时，把 `RESUME_ARCHIVE` 设为那个目录：里面按原样放 `codex/`、`pi/` 子目录（`.jsonl` 或 `.jsonl.zst`）和一个 `MANIFEST.tsv`。这个文件变了才会重新扫描；恢复归档会话时会先拷回原位置。

## 边界

- 只能搜到你输入的话和 agent 的回复。工具输出、注入的上下文、子 agent、无头调用（`claude -p`、`codex exec`）都不收录。
- 各家的会话格式没有公开文档，agent 升级后可能变化。

## 开发

```bash
go test .   # 用临时 HOME 和假的 agent
```

MIT 许可。基于 [fzf](https://github.com/junegunn/fzf) 和 [modernc.org/sqlite](https://gitlab.com/cznic/sqlite)。独立项目，与文中提到的 agent 和服务没有隶属关系。
