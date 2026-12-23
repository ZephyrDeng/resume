# resume

[中文](README.zh-CN.md)

Find any past Claude Code, Codex, pi or Antigravity (agy) session on your machine by keyword, and continue it in its original git worktree, even if that worktree has been deleted.

```bash
resume                      # recent sessions
resume checkout flaky test  # matches titles, paths, branches and the conversation itself
```

In a terminal this opens a picker: Enter resumes the session right there. Agents and scripts use `--json` and never see the picker.

- One binary with SQLite and fzf built in. macOS and Linux.
- Everything is local. Nothing leaves your machine unless you turn on [Jev reranking](#optional-jev-reranking).
- Partial matches work: get one word wrong and the session still shows up. Chinese, Japanese and Korean are supported.
- CLI messages are currently in Chinese.

## Install

```bash
mkdir -p ~/.local/bin && curl -fsSL "https://github.com/ZephyrDeng/resume/releases/latest/download/resume_$(uname -s)_$(uname -m).tar.gz" | tar -xz -C ~/.local/bin resume
```

Make sure `~/.local/bin` is on your `PATH`. Run the same command again to update. With Go installed, `go install github.com/ZephyrDeng/resume@latest` works too.

The macOS binaries are not notarized. The command above is unaffected, but a copy downloaded in a browser is blocked until you run `xattr -d com.apple.quarantine resume`.

The first run builds an index, which takes about 5 seconds for 2,200 coding sessions on an Apple M4. Later searches take about 0.1 seconds.

## For agents

```bash
resume --json <words…>        # top 20 as a JSON array, [] when nothing matches
resume --show <id> [words…]   # branch, how it would be restored, matching text, latest messages
resume -o <id>…               # reopen in a new Rex window
```

Each result has `id`, `agent`, `state` (`ready`, `running`, `dir_deleted`, `archived`), `time`, `title`, `cwd`, `branch`, `file` and `excerpts`. The session that runs the command is left out, since it always contains the words it just searched for.

The bundled skill, [`resume-session`](skills/resume-session/SKILL.md), teaches an agent this flow:

```bash
npx skills add ZephyrDeng/resume             # Claude Code, Codex and others
pi install git:github.com/ZephyrDeng/resume  # pi: the skill plus the branch hook below
resume --skill                               # or print it and put it wherever you like
```

It is not called `resume` because a skill with that name would replace Claude Code's own `/resume`.

## What happens on resume

1. Directory still there: the agent's own resume command runs in it.
2. Worktree deleted: it is recreated at the same path from its branch, or from the last recorded commit. If neither is known, the session opens in the main repository, then in your home directory.
3. Already running in [Rex](https://www.superlogical.com/rex/docs): that pane gets focus.

Rex is optional. Without it you lose `-o`, multi-select and the "running" state. Worktrees under `.claude/worktrees`, `.worktrees`, `.rex-worktrees` and `orca/workspaces` are recognised.

If a Claude session was last in bypass-permissions mode, it is resumed with `--dangerously-skip-permissions`.

### Branch hooks for pi and agy

Claude Code and Codex store the branch in their session files. pi and agy do not, so a small hook records it. For pi, the `pi install` line above includes it. For agy, add this to `~/.gemini/config/hooks.json`:

```json
"resume": {
  "SessionStart": [{ "type": "command", "command": "resume --hook", "timeout": 5 }],
  "Stop": [{ "type": "command", "command": "resume --hook", "timeout": 5 }]
}
```

## Ranking

1. Sessions whose title, path or branch contains every word come first, newest first.
2. The rest are ordered by BM25 over passages of about 600 characters.
3. A single word gives nothing to compare, so literal matches are ordered by recency.

### Optional: Jev reranking

[Jev](https://docs.typesafe.ai) can pick the best match among the top 40 local results:

```bash
export RESUME_JEV_URL=https://api.typesafe.ai   # or a compatible gateway
export RESUME_JEV_KEY=…
export RESUME_JEV_MODEL=jev-latest              # default
export RESUME_JEV_DELAY=300ms                   # default; any duration such as 1s, or manual
```

In the picker, local results show up at once and Jev reorders them after you stop typing for `RESUME_JEV_DELAY`. Typing, moving the cursor or marking a session cancels it, so the list never changes while you are choosing. With `manual` it runs only on Ctrl-R. `--json` and piped output always use it.

Single-word searches skip it, except on Ctrl-R. If it fails or takes over 3 seconds, you get the local order and the reason.

**This sends conversation text to that service**: title, project folder, date, the first 140 characters and the best matching passage (about 200) of 40 sessions, around 9,000 tokens each time it runs. Common key and password formats are masked first, but that cannot catch everything.

Measured with Jev 1.16 on 161 queries against the author's own history, with titles removed from the index:

| Query | Ranked 1st | In top 5 |
|---|---|---|
| First three words of the title | 39% → 51% | 57% → 68% |
| Project name + two words | 43% → 60% | 70% → 83% |

## Benchmark

[LongMemEval-S](https://github.com/xiaowu0162/LongMemEval) (ICLR 2025) asks questions whose answers sit in past chat sessions. All 19,195 sessions are written as Claude Code files, and each tool searches for 470 questions with a temporary home directory. A question counts as found when a session holding its answer is in the top results. "Three words" keeps only the three rarest words of the question, closer to what people type.

| All 19,195 sessions | Query | Top 1 | Top 5 | Top 10 | Median time |
|---|---|---|---|---|---|
| **resume** | full question | **29.4%** | **50.6%** | **58.5%** | **163 ms** |
| [fast-resume](https://github.com/angristan/fast-resume) 2.17.0 | full question | 20.0% | 40.6% | 52.1% | 489 ms |
| Plain BM25 | full question | 25.5% | 47.4% | 56.0% | – |
| **resume** | three words | **22.6%** | **44.9%** | **53.2%** | **135 ms** |
| fast-resume 2.17.0 | three words | 18.5% | 37.4% | 44.7% | 463 ms |
| Plain BM25 | three words | 22.3% | 40.6% | 51.3% | – |

With only the roughly 48 sessions that belong to each question, as in the paper, all three are close: top 5 is 95.7%, 94.7% and 96.8% for the full question.

Measured on a 2019 MacBook Pro (Intel i9-9880H) on 2026-12-24, without Jev and without network access. The time covers the whole command, including the check for new sessions. These are everyday English chats, not coding sessions, so treat the numbers as a comparison between tools. The paper reports its retrieval scores on a larger variant of the dataset, so they are not comparable. To reproduce (277 MB download, about 2 GB of disk; `-haystack` runs the small setup):

```bash
go run ./bench -dir /tmp/bench -fr "$(which fr)"
```

## resume or fast-resume?

[fast-resume](https://github.com/angristan/fast-resume) does the same job for 14 agents instead of 4. It also tolerates typos, filters by agent, directory and date, and installs from Homebrew, Nix or npm. Its picker is also faster: on the machine above the list appears after 37 ms against 119 ms, and each keystroke takes 36 ms against 69 ms.

Choose `resume` if any of these matter to you:

- **Deleted worktrees.** `resume` recreates them. fast-resume cannot resume a session whose directory is gone ([#87](https://github.com/angristan/fast-resume/issues/87)).
- **Searching in Chinese.** We searched the author's own 2,217 sessions for three words taken from an earlier message. When the message contained Chinese, the right session was in the top 5 81% of the time, against 31% for fast-resume. For English messages it was 25% against 20%.
- **Rex.** A session that is already running gets focus instead of being opened a second time.
- **Archived sessions.** Sessions moved to another disk stay searchable, even compressed ones.

## Files

| Path | Contents |
|---|---|
| `~/.cache/resume/` | Index, including conversation text; readable only by you. Safe to delete, it is rebuilt. |
| `~/.local/share/resume/notes.db` | Recorded branches and commits. Cannot be rebuilt. |

If you move old sessions elsewhere, set `RESUME_ARCHIVE` to a directory with `codex/` and `pi/` subfolders laid out like the originals (`.jsonl` or `.jsonl.zst`) and a `MANIFEST.tsv`. The folder is rescanned whenever that file changes, and an archived session is copied back when you resume it.

## Limits

- Only what you typed and what the agent answered is searchable. Tool output, injected context, subagents and headless runs (`claude -p`, `codex exec`) are skipped.
- Session formats are undocumented and can change with any agent release.

## Development

```bash
go test ./...   # uses a temporary HOME and fake agents
```

MIT. Built on [fzf](https://github.com/junegunn/fzf) and [modernc.org/sqlite](https://gitlab.com/cznic/sqlite). Independent project, not affiliated with the agents or services named here.
