# resume

[中文](README.zh-CN.md)

Find any past coding-agent session on your machine by keyword, and continue it in its original git worktree, even if that worktree has been deleted. Works with 14 agents, including Claude Code, Codex, Cursor and Copilot.

```bash
resume                      # recent sessions
resume checkout flaky test  # matches titles, paths, branches and the conversation itself
```

In a terminal this opens a picker: Enter resumes the session right there. Agents and scripts use `--json` and never see the picker.

- One binary, no services, nothing else to install. macOS and Linux.
- Fast: a search over 19,000 sessions takes under 40 ms, new sessions included. See the [benchmark](#benchmark).
- Search and organization run locally by default. [Jev reranking](#optional-jev-reranking) and [model naming](#organize-local-rex-windows) can send text to a provider.
- Forgiving: a wrong or misspelled word does not hide the session. Chinese, Japanese and Korean are supported.
- Search and recovery messages are currently in Chinese.

## Install

```bash
mkdir -p ~/.local/bin && curl -fsSL "https://github.com/ZephyrDeng/resume/releases/latest/download/resume_$(uname -s)_$(uname -m).tar.gz" | tar -xz -C ~/.local/bin resume
```

Make sure `~/.local/bin` is on your `PATH`. Run the same command again to update. With Go installed, `go install github.com/ZephyrDeng/resume@latest` works too.

The macOS binaries are not notarized. The command above is unaffected, but a copy downloaded in a browser is blocked until you run `xattr -d com.apple.quarantine resume`.

The first run builds an index, which takes about 12 seconds for 5,500 coding sessions on an Apple M4. Later searches take about 0.02 seconds.

## Picker

The **sessions** tab lists conversations; the **worktrees** tab lists checkouts, including those without any session, and Enter shows the sessions inside one. In both, `◆` is a main repository, a green `⎇` a worktree, and a red `⎇` a deleted worktree that can be recreated.

| Key | Action |
|---|---|
| Enter | Resume here; if the session is already running, switch to it |
| Ctrl-O | Resume in a new window or tab |
| Tab | Select several, then Enter opens each in its own window |
| Ctrl-T | Sessions / worktrees |
| Shift-Tab | Next agent |
| Ctrl-R | [Jev reranking](#optional-jev-reranking), if configured |
| Shift-↑ Shift-↓ | Scroll the preview |

Tabs, agents and rows can be clicked. Mark `●` is running, `▪` archived, `✗` directory deleted.

### Filters

Write them anywhere in the query, in the picker or with `--json`:

```text
agent:claude,codex   -agent:pi    agent:!pi       names can be shortened
dir:backend          dir:backend,!test            text in the directory path
date:today  yesterday  week  month  <2d  >1w      units: m h d w mo y
```

## Agents

Claude Code, Codex, pi, Antigravity (agy), Cursor CLI, Grok, Copilot CLI, Copilot in VS Code, OpenCode, Crush, Kimi, Hermes, Vibe and fx.

Reading was checked against real sessions for Claude Code, Codex, pi, agy, Cursor, Grok, Crush and Copilot in VS Code. The other six are covered by test files only, written after the parsers of fast-resume; please open an issue if one of them misreads your sessions. VS Code has no command to open a given chat, so `resume` opens its folder.

## For agents

```bash
resume --json <words…>        # top 20 as a JSON array, [] when nothing matches
resume --show <id> [words…]   # branch, how it would be restored, matching text, latest messages
resume -o <id>…               # reopen in a new terminal window
```

Each result has `kind` (`session`, or `worktree` for a checkout without sessions), `id`, `agent`, `state` (`ready`, `running`, `dir_deleted`, `archived`), `time`, `title`, `cwd`, `branch`, `file` and `excerpts`. The session that runs the command is left out, since it always contains the words it just searched for.

The bundled skill, [`resume-session`](skills/resume-session/SKILL.md), teaches an agent this flow:

```bash
npx skills add ZephyrDeng/resume             # Claude Code, Codex and others
pi install git:github.com/ZephyrDeng/resume  # pi: the skill plus the hook below
resume --skill                               # or print it and put it wherever you like
```

It is not called `resume` because a skill with that name would replace Claude Code's own `/resume`.

## What happens on resume

1. Directory still there: the agent's own resume command runs in it.
2. Worktree deleted: it is recreated at the same path from its branch, or from the last recorded commit. If neither is known, the session opens in the main repository, then in your home directory.
3. Already running: `resume` switches to that window instead of opening the session twice.

Worktrees under `.claude/worktrees`, `.worktrees`, `.rex-worktrees` and `orca/workspaces` are recognised.

Running sessions are read from the process list, so no terminal needs to be set up for that. Switching windows and opening new ones works in:

| Terminal | Requirement |
|---|---|
| [Rex](https://www.superlogical.com/rex/docs), tmux, WezTerm | None |
| Ghostty 1.4+, iTerm2, Terminal.app | macOS asks once for permission to control the app |
| kitty | `allow_remote_control` and `listen_on` in `kitty.conf` |

Rex and tmux were tested for real, the others only with simulated commands. From any other terminal, new windows open in Rex if it is installed. Without it, Enter still resumes in place, and for a running session `resume` prints its terminal, process and tty.

Claude Code, Cursor and Vibe sessions that last ran without permission prompts are resumed the same way.

### Hooks for pi and agy

Claude Code and Codex store the branch in their session files. pi and agy do not, so a small hook records it. The hook also notes which process runs which session, for agents that do not show it. For pi, the `pi install` line above includes it. For agy, add this to `~/.gemini/config/hooks.json`:

```json
"resume": {
  "SessionStart": [{ "type": "command", "command": "resume --hook", "timeout": 5 }],
  "Stop": [{ "type": "command", "command": "resume --hook", "timeout": 5 }]
}
```

## Organize local Rex windows

`resume --rename` previews proposed names and window moves by project. Use `apply` to make the changes once or `watch` to apply them at startup and as sessions change. It requires a running local Rex server with a CLI that supports `rex do` and JSON events. Search, recovery and hooks work independently.

```bash
resume --rename                         # preview all local sessions
resume --rename apply                   # apply once and verify the result
resume --rename new -c "$PWD" --window "Login fix" -- codex
resume --rename watch --interval 60     # foreground, Ctrl+C to stop
resume --rename watch --model haiku     # optional asynchronous naming
```

`new` prints the full session ID. Use `--name` outside Git.

Review the preview first. Two lowercase words joined by a hyphen can look like a generated session name. Explicit names from `new` and observed manual edits are protected. The organizer groups checkouts by their main repository and skips mixed or uncertain sessions. It moves idle sessions’ windows to the busiest or largest session in the project. Running programs keep their old `REX_SESSION`. Only sources emptied by this run are removed after checking for windows and detached blocks. Rex cannot combine that check and deletion atomically, so avoid opening windows in a source during cleanup.

Native agent and terminal titles take priority. Local keywords and project or agent names fill gaps. Only `--model haiku` or `--model pi:provider/model` enables inference. Even a preview with this option can incur charges. The selected CLI receives up to 12 verified, screened requests of 8–180 characters per batch. Screening can miss sensitive information. One-shot commands wait up to 20 seconds for one batch. Watch applies local changes first and checks each result against the current window and request. Applied runs track label and request hashes in `~/.local/state/rex-rename/labels.json`. A preview does not save results.

Optional `~/.config/resume/organize.json` settings apply only to the organizer.

```json
{
  "language": "native",
  "aliases": {"example-api": "Example", "example-web": "Example"},
  "exclude": ["shared"],
  "conflict": ["Example"],
  "keywords": [{"pattern": "code review", "label": "Code review"}]
}
```

`native` keeps the title language and repository name. `zh` uses Chinese labels and `en` requests English model titles. Give sibling repositories the same alias to group them. Keys are lowercase repository names or canonical paths. Exclude shared directory names or absolute paths. A conflicting project term in a window label keeps the session separate. Keyword patterns are case-insensitive Go regular expressions, tried in order.

## Ranking

1. Sessions whose title, path or branch contains every word come first, newest first.
2. The rest are ordered by BM25 over passages of about 600 characters. A word that almost never occurs is taken as a typo of the closest one (one letter off, two for words of 8 letters or more).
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

Requests go through the system's `curl`. Single-word searches skip it, except on Ctrl-R. If it fails or takes over 3 seconds, you get the local order and the reason.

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
| **resume** | full question | **29.4%** | **50.6%** | **58.5%** | **38 ms** |
| [fast-resume](https://github.com/angristan/fast-resume) 2.17.0 | full question | 20.2% | 40.6% | 51.9% | 429 ms |
| Plain BM25 | full question | 25.5% | 47.4% | 56.0% | – |
| **resume** | three words | **22.6%** | **44.9%** | **53.2%** | **36 ms** |
| fast-resume 2.17.0 | three words | 18.7% | 37.4% | 44.7% | 400 ms |
| Plain BM25 | three words | 22.3% | 40.6% | 51.3% | – |

Peak memory during a search is 58 MB for `resume` and 33 MB for fast-resume. In the picker, the list appears after about 15 ms against 18 ms, and a keystroke is fully drawn after 7 ms against 30 ms.

With only the roughly 48 sessions that belong to each question, as in the paper, all three are close: top 5 is 95.7%, 94.7% and 96.8% for the full question.

Measured on a 2019 MacBook Pro (Intel i9-9880H) on 2026-12-24, without Jev and without network access. The two tools took turns, question by question. The time covers the whole command, including the check for new sessions. These are everyday English chats, not coding sessions, so treat the numbers as a comparison between tools. The paper reports its retrieval scores on a larger variant of the dataset, so they are not comparable. To reproduce (277 MB download, about 2 GB of disk; `-haystack` runs the small setup):

```bash
go run ./bench -dir /tmp/bench -fr "$(which fr)"
```

## resume or fast-resume?

[fast-resume](https://github.com/angristan/fast-resume) does the same job for the same 14 agents, also with typo tolerance and filters. It installs from Homebrew, Nix or npm, which `resume` does not. `resume` adds:

- **Speed.** A search is about 11 times faster on the benchmark above, and a keystroke in the picker about 4 times.
- **Deleted worktrees.** `resume` recreates them. fast-resume cannot resume a session whose directory is gone ([#87](https://github.com/angristan/fast-resume/issues/87)).
- **Searching in Chinese.** We searched the author's own 2,217 sessions for three words taken from an earlier message. When the message contained Chinese, the right session was in the top 5 81% of the time, against 31% for fast-resume. For English messages it was 25% against 20%. (Measured with 0.3.0.)
- **Running sessions.** They get focus instead of being opened a second time.
- **Archived sessions.** Sessions moved to another disk stay searchable, even compressed ones.

## Files

| Path | Contents |
|---|---|
| `~/.cache/resume/` | Index, including conversation text; readable only by you. Safe to delete, it is rebuilt. |
| `~/.local/share/resume/notes.db` | Recorded branches and commits. Cannot be rebuilt. |

If you move old sessions elsewhere, set `RESUME_ARCHIVE` to a directory with `codex/` and `pi/` subfolders laid out like the originals (`.jsonl` or `.jsonl.zst`) and a `MANIFEST.tsv`. The folder is rescanned whenever that file changes, and an archived session is copied back when you resume it.

## Limits

- If two sessions of the same agent run in one directory and neither shows its id, neither is marked as running.
- Only what you typed and what the agent answered is searchable. Tool output, injected context, subagents and headless runs (`claude -p`, `codex exec`) are skipped.
- Session formats are undocumented and can change with any agent release.

## Development

```bash
go test ./...   # uses a temporary HOME and fake agents
```

MIT. Agent databases are read with [modernc.org/sqlite](https://gitlab.com/cznic/sqlite). The locations and formats of the newer agents were learned from [fast-resume](https://github.com/angristan/fast-resume) (MIT). Independent project, not affiliated with the agents or services named here.
