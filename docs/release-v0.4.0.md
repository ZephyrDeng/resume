# resume v0.4.0

## Find the session you remember

- Narrow searches with `branch:fix` or find an operation with `type:tool git checkout`. Tool results stay out of the conversation index.
- Run `resume --saved save fixes branch:fix date:today` and later `resume --saved run fixes` to see current matches. Ctrl-Y opens local suggestions. Tab accepts a suggestion in that mode and still selects multiple sessions elsewhere.
- Search attachments with `resume --images --json`. Compare a local example with `--similar`. Optional OCR and local model descriptions have their own cache.
- The picker highlights exact text, identifies spelling matches and distinguishes Jev scores from verified quotes. Labels use sourced terminal marks or text names. Bash, Fish and Zsh have static completions.

## Control terminal changes

Preview with `resume --rename`. Use `resume --rename apply --rename-only` for labels alone. The default Rex apply can transfer idle windows between sessions for the same project. It reports confirmed changes, unverified writes and reasons for skipping. Rex 1.0.1 lacks an atomic conditional delete, so even empty sources are retained. `--cleanup-only` checks existing sources without moving windows.

Use `--terminal` to target tmux, WezTerm, kitty, Ghostty, iTerm2 or Terminal.app. Native adapters change project titles only. Taking over automatic tmux titles requires `--take-over-tmux`. See the [platform checks](validation.md) before applying changes.

## Upgrade notes

The text index rebuilds once. No source sessions are rewritten. Standalone installations in `~/.local/bin` can check, update and roll back with `resume --update check`, `resume --update` and `resume --update rollback`. Automatic installation is opt-in with `RESUME_AUTO_UPDATE=1`. GitHub digests and release checksums share a trust source. Use your usual installer for package-managed binaries.

## 中文

- 新增分支筛选、工具调用搜索、按名称保存搜索条件与三种 shell 的参数补全。收藏每次重跑都使用最新索引。Ctrl-Y 开启联想，Tab 接受，普通模式仍可多选。
- 选择器区分精确命中、真实拼写匹配和经过核对的 Jev 引文。终端标识采用有来源的字符或名称。图片使用独立索引，支持附件定位、本机 OCR、相似图和可选本机模型描述与语义检索。
- `resume --rename apply --rename-only` 只改名。Rex 默认还可能在同一项目内迁移空闲来源的窗口。改动须经确认和读回。Rex 1.0.1 无法原子检查并删除，迁空来源会保留。可用 `--cleanup-only` 单独核对。其余六个终端只改标题。接管 tmux 自动标题需明确加 `--take-over-tmux`。
- 首次升级会重建一次文字索引。独立安装支持检查、升级和回滚。自动更新需显式开启。校验信息来自同一 GitHub 仓库，不提供独立签名。包管理器安装仍用原工具升级。

See [format coverage](sources.md), [terminal marks](identity.md) and [verification results](validation.md).
