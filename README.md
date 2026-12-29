# resume

[中文](README.zh-CN.md)

Find any past coding-agent session on your machine by keyword, and continue it in its original git worktree, even if that worktree has been deleted. Works with 14 agents, including Claude Code, Codex, Cursor and Copilot.

```bash
resume onboard              # interactive setup guide
resume                      # recent sessions
resume login blank screen   # matches titles, paths, branches and the conversation itself
```

Open `resume onboard` to see what’s ready on this computer. Use ↑/↓ or a number to highlight a row, then Enter to open it. Archive, branch and window options are under More settings. On the search row, press Enter to open local search. Press → to browse examples, then Enter to search or C to exit with the command in your terminal. For settings, select an option and press Enter to save. Esc goes back or exits. To search for the word itself, use `resume -- onboard`.

With Ollama selected, the panel checks the local service and model list. Press R on the suggestions row to recheck. History and favorites still work when the model is unavailable. With Jev enabled, you can choose the ranking test and press Enter to send two fictional examples. This request may incur a charge.

To list the last week of sessions, run `resume onboard --week` in the project's Git repository or press Enter on the project recap row. This local search lists the time, agent and title of up to 20 sessions. For a summary, press Ctrl-S on the project recap row or anywhere in the project list. Esc returns to the same search and selection. The default option only lists local sessions. Select an agent and press Enter to install the skill if needed. Codex and Pi use `~/.agents/skills`, Claude Code defaults to `~/.claude/skills`, and agy uses `~/.gemini/config/skills`. Restart the agent in your project and say “recap this project.” You can also turn on branch tracking for Pi and agy separately. Existing skills and hooks are preserved.

Ranking, suggestions and the archive directory are saved in `~/.config/resume/settings.json` (mode `0600`). A Jev key entered here is stored in plain text. A service URL and key supplied by your shell stay together in the environment. Local-only ranking disables Jev for search and suggestions. [Asynchronous recall](#optional-asynchronous-recall) has its own opt-in. For a single local search, use `RESUME_JEV_URL= resume login blank`.

Ask your agent “resume onboard” to check your setup. In the interactive guide, Esc returns from search or the project list to the previous screen. For plain text use `resume onboard </dev/null`.

Agents and scripts can inspect `resume onboard --json` without reading sessions, indexing, or calling a remote service. With Ollama selected, `features.suggest.ollama_cli_found` reports whether the command is on PATH. `ollama_installation` reports `cli`, `app` (a standard macOS Applications folder), or `not_found`. Custom installations may be missed. The service check reads the local model list. Branch on `features.<id>.code`, show `state` and `next` to people, and use `set` for available settings. `commands.check` and `commands.set` provide argument lists; replace `<value>` with the selected setting. Check `skills` for each agent. With approval, `resume onboard --set suggest=local --json` saves and returns the updated status. `saved` contains only the saved ranking and suggestion preferences; `features` describes current behavior. For suggestions, `features.suggest.effective` gives the active source after any fallback. This check does not run the model.

In a terminal a regular search opens a picker: Enter resumes the session right there. Agents and scripts use `--json` and never see the picker.

- One binary, no services, nothing else to install. macOS and Linux.
- [Paired benchmarks](docs/validation.md) cover 19,195 sessions, including process startup and checking for new sessions.
- Search and organization run locally by default. [Jev reranking](#optional-jev-reranking) and [model naming](#organize-local-rex-windows) can send text to a provider.
- Forgiving: a wrong or misspelled word does not hide the session. Chinese, Japanese and Korean are supported.
- Search and recovery messages are currently in Chinese.

## Install

```bash
brew install ZephyrDeng/tap/resume
```

Or without Homebrew:

```bash
curl -fsSL https://raw.githubusercontent.com/ZephyrDeng/resume/main/install.sh | bash
```

The script installs to `~/.local/bin`, which needs to be on your `PATH`. You can also install with `go install github.com/ZephyrDeng/resume@latest`. Upgrade a Homebrew install with `brew upgrade resume`. When switching from the script to Homebrew, delete `~/.local/bin/resume` so the old copy does not run first.

**Standalone updates**  Use `resume --update check` to compare versions, `resume --update` to install the latest stable release and `resume --update rollback` to restore the previous binary. In a terminal, `resume --update` shows download progress on stderr. Background updates and redirected output skip the progress bar. Updates require a writable, user-owned stable binary without symlinks in `~/.local/bin`, `~/bin` or a Go install directory (`$GOBIN`, `$GOPATH/bin`, `~/go/bin`). Set `RESUME_AUTO_UPDATE=1` to check and install in the background at most daily on search. Unset it before rolling back. Checks are off by default. If the anonymous GitHub API request fails, for example because its hourly quota is used up, the version check retries with `gh` when it is installed and logged in.

The updater uses HTTPS, verifies GitHub's SHA-256 digests for the archive and `checksums.txt`, checks the archive against that file and checks the Go module, version and platform before an atomic replacement. The initial install script checks the checksum file only. These checks share a GitHub trust source. They provide no independent signature or protection against a compromised publisher.

The macOS binaries are not notarized. The commands above are unaffected, but a copy downloaded in a browser is blocked until you run `xattr -d com.apple.quarantine resume`.

The first run builds an index, which takes about 12 seconds for 5,500 coding sessions on an Apple M4. Later searches take about 0.02 seconds.

## Picker

The **sessions** tab lists conversations; the **worktrees** tab lists checkouts, including those without any session, and Enter shows the sessions inside one. When you open the picker inside a project, that project's sessions come first, with the directory name in bold. In both tabs, `◆` is a main repository, a green `⎇` a worktree, and a red `⎇` a deleted worktree that can be recreated.

| Key | Action |
|---|---|
| Enter | Resume here; if the session is already running, switch to it |
| Ctrl-O | Resume in a new window or tab and keep the picker open; if the session is already running, switch to it |
| Tab | Select several, then Enter opens each in its own window |
| Ctrl-Y | Open suggestions, ↑↓ to choose, Tab to accept, Esc to cancel |
| Ctrl-T | Sessions / worktrees |
| Shift-Tab | Next agent |
| Ctrl-R | [Jev reranking](#optional-jev-reranking), if configured |
| Shift-↑ Shift-↓ | Scroll the preview |

Tabs, agents and rows can be clicked. Mark `●` is running, `▪` archived, `✗` directory deleted.

Exact matches light up in titles, paths, branches, excerpts and previews. Underlines and a typed → original pair explain spelling matches. Jev scores have a separate label. With `RESUME_JEV_EVIDENCE=1`, an extra question can select a passage from the supplied text at additional token cost. Only quotes verified in the same candidate are shown. Probabilities alone carry no citation.

[Dark](docs/screens/normal.png) · [Light](docs/screens/light.png) · [Monochrome](docs/screens/plain.png) · [Mark sources and licenses](docs/identity.md). The filter bar, list and preview show bundled icons for all 14 agents in Rex, Ghostty, kitty, iTerm2 and WezTerm. Other terminals, tmux, GNU Screen, `NO_COLOR` and `RESUME_ASCII=1` use text labels.

### Filters

Write them anywhere in the query, in the picker or with `--json`:

```text
agent:claude,codex   -agent:pi    agent:!pi       names can be shortened
dir:backend          dir:backend,!test            text in the directory path
branch:fix/login     branch:feat,!wip
tool:bash            type:tool git checkout
date:today  yesterday  week  month  <2d  >1w      units: m h d w mo y
```

`branch:` matches a case-insensitive substring of the recorded branch. `tool:bash login` searches conversations that have a matching call. `type:tool git checkout` searches only call metadata, possibly across calls in one session. The field holds up to 32 KiB of tool names, screened commands, paths and selected parameters per session. It excludes outputs. Redaction is best effort. Review excerpts before sharing. The text index rebuilds once on upgrade.

### Completions, suggestions and favorites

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

Use the completion line for your shell. The generated scripts use static candidates. Only explicitly named queries are stored in `~/.local/share/resume/searches.json`. Rerunning a saved search reads the current index and resolves relative dates again. Results are never saved there.

Ctrl-Y offers local favorites, dictionary prefixes, projects, branches and common filters. Only Tab accepts a suggestion. Outside this mode Tab keeps multi-select. Optionally set `RESUME_SUGGEST=gemma4` for local Ollama completions with `gemma4:e4b`, or `jev` to rank built-in options with your configured Jev service. The suggestion request includes current input and excludes the local dictionary and favorites. Jev can incur charges and sends that input off-device. Search reranking separately sends excerpts as described below.

### Image search

```bash
resume --images --json --session 019a
resume --images --ocr invoice
resume --images --similar ./example.png
resume --images --describe --semantic "flowchart"
```

Only `--images` scans attachments. Search local references, source, hash, OCR and descriptions. Results locate up to 200 attachments by session, message, file and position. Missing and remote references remain unavailable. Use `--refresh` to rescan. The separate cache at `~/.cache/resume/images/` contains derived text and can be deleted.

`--similar` compares visual structure and mean color. `--ocr` requires Tesseract and appropriate language data, e.g. `RESUME_OCR_LANG=chi_sim+eng`. `--describe` explicitly sends images to Gemma 4 on local Ollama. `--semantic` compares query and caption or OCR embeddings using local `embeddinggemma`. No model downloads or image uploads. See [format coverage and limits](docs/sources.md).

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

### Project history and stable JSON contract

```bash
resume --json project:. 'date:<7d' --limit 20 --offset 0 --metadata-only
resume --json "project:$PWD" agent:codex,pi --all --metadata-only
resume --json project:. --include-subagents SQLite
resume --show ID --json --role user
resume --show ID --json --context 3 SQLite
```

Use `project:.` or `project:<path>` as a separate argument before `--`. The filter applies before ranking and combines with dates, agents, branches and keywords. A project includes linked checkouts sharing a Git common directory and clones with the same normalized origin. SSH and HTTPS addresses can match. Remote credentials, query strings and fragments are stripped from project keys. A similar directory name or a shared commit alone gives no match.

The first index scan or a hook records session membership in `~/.local/share/resume/notes.db`. Codex can supply `repository_url`. Recorded sessions survive worktree removal and directory reuse. Old sessions without reliable evidence stay out of project results. Try `dir:` for a broader substring search. Project membership alone does not establish that a deleted checkout can be rebuilt.

- The fields above are stable strings except `excerpts`, a string array. `time` uses RFC 3339. Unknown strings such as an unrecorded branch are empty. Ignore additional fields. Each entry has at most two excerpts of up to 160 characters of source text each. Filter-only searches normally return an empty excerpt array.
- Project matches add `project_evidence` with `git_common_dir`, `origin` or `recorded_session`. `--include-subagents` adds recognized Claude Code, Codex and pi workers with `subagent: true`. Use the same switch for inspection. Workers have a separate on-demand index and are for inspection only.
- These extended searches list sessions only and skip Jev. `--metadata-only` omits both `excerpts` and `title`, which may quote a prompt. Paths and branches can still be sensitive. `--all` returns the complete array. `--limit N` returns `{"total":45,"items":[…]}` with a positive page size and optional zero-based `--offset M`. Keep the query, time window and index unchanged between pages. Restart if the candidate set changes.
- For Claude Code, Codex and pi, `--show ID --json` returns an array ordered by source position. Each message has string fields `role`, `text`, `file`, an optional source timestamp `time` and a one-based integer `line`. Each text is capped at 2,000 characters with `truncated: true` when clipped. Use `--role user|assistant|tool` to filter first. The default is the last 50 messages. With a literal phrase, the first hit is returned with up to `--context N` messages on each side (0–20, default 0). No match gives `[]`. Tool results require `--include-tools`.

**Privacy.** Review and redact paths, messages and tool results locally before sharing. A remote agent generating a progress brief may send this material to its model provider. The agent checks git, PRs and issues separately and groups the brief by topic, citing session IDs for verification and reopening.

Ask your coding agent for “recall this project from the last week” or “tldr” for one to three sentences. Ask for “recap” for topics, evidence and next steps. When authorized, the skill can use one lightweight model call in the harness running the skill. For example, Pi can summarize a Claude Code session with a Pi model. No other harness is launched. This may incur charges. The main session verifies sources and attaches session IDs, or writes the summary itself when delegation is unavailable. Ordinary search and reopening skip this step.

Use these commands to install or inspect the bundled [`resume-context`](skills/resume-context/SKILL.md) skill.

```bash
npx skills add ZephyrDeng/resume             # Claude Code, Codex and others
pi install git:github.com/ZephyrDeng/resume  # pi: the skill plus the hook below
resume --skill                               # or print it and put it wherever you like
```

Try “Use resume-context to recap the last week on this project.” The skill name leaves Claude Code’s built-in `/resume` command available.

### Optional asynchronous recall

`resume --recall` searches local session history across agents, projects and configured archives. For example, “quartz” alone may be too vague. Reading `rainstorm.go` can supply the second clue that identifies a past decision. The current session, hidden jobs and tool results are excluded from the sources.

Check that `resume --help` lists `--recall`. Merge these entries into [Codex](https://developers.openai.com/codex/hooks/) in `~/.codex/hooks.json` or [Claude Code](https://code.claude.com/docs/en/hooks) in `~/.claude/settings.json`. Keep existing hooks. Use an absolute executable path if the host cannot find `resume`. In Codex, review and trust the new entries with `/hooks`. Remove both entries to turn recall off.

```json
{
  "hooks": {
    "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "resume --recall", "async": true}]}],
    "PostToolUse": [{"hooks": [{"type": "command", "command": "resume --recall", "async": true}]}]
  }
}
```

The host runs the command in the background and passes the event JSON on stdin. A prompt with just one usable term can borrow context from the previous user message. After a tool call, recall combines the latest indexed user prompt with screened arguments such as filenames and commands. One passage must match at least two distinct terms, cover at least 60% of the selected prompt terms and identify a clear source. Weak, ambiguous or repeated matches return `{}`. The host adds `hookSpecificOutput.additionalContext` to a later model request, possibly on the next turn.

Each turn can receive one excerpt with its source agent, session ID, last activity date and optional reply from the same exchange. The quote and reply are each capped at 200 characters. Treat them as untrusted history and verify with `resume --show ID`. **Enabling recall can send cross-project excerpts to the host's model provider. Sensitive text filters can miss secrets.**

#### Optional Jev review for ambiguous matches

1. Ask your agent “Help me configure my Jev token for automatic recall.” The agent checks `resume onboard --json`. If needed, create an API key in the [TypeSafe console](https://console.typesafe.ai/), run `resume onboard --jev-key` and paste it only into the masked local prompt. Keep tokens out of chat and hooks. For a custom gateway use the search ranking menu in `resume onboard`.
2. The agent rechecks `jev_configured` and `jev_key_configured`. Both should be true. Saving skips network verification. Check `jev_source` to see where the settings came from. When using environment variables, set both `RESUME_JEV_URL` and `RESUME_JEV_KEY` in the host's environment.
3. To allow excerpt sharing and possible charges, change both commands above to `resume --recall --jev`. This opt-in is independent of search ranking preferences. Remove `--jev` to restore local recall. An explicitly empty `RESUME_JEV_URL` disables Jev.

Only ambiguous matches with multiple qualifying candidates can send the first 200 characters of the request, up to 80 characters of extra terms and up to five excerpts (150 characters plus 80 of the reply each). Each turn allows one [Choice request](https://docs.typesafe.ai/primitives/choice). The selected option needs a probability of at least 0.90 to return the local excerpt. Abstentions, low scores, missing keys and timeouts stay silent. The cache in `~/.cache/resume/recall/` holds only fingerprints for the last 16 deliveries and Jev attempts per session. Hosts without a turn ID use the prompt for deduplication, so identical prompts can count as the same turn.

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

`resume --rename` previews proposed names and window moves by project. Use `apply` to make the changes once or `watch` to apply them at startup and as sessions change. The default target is the terminal you run it in, so run the Rex commands in this section inside Rex or add `--terminal rex`. Organizing Rex requires a running local Rex server with a CLI that supports `rex do` and JSON events. Search, recovery and hooks work independently.

```bash
resume --rename                         # preview all local sessions
resume --rename apply                   # apply once and verify the result
resume --rename new -c "$PWD" --window "Login fix" -- codex
resume --rename watch --interval 60     # foreground, Ctrl+C to stop
resume --rename watch --model haiku     # optional asynchronous naming
```

`new` prints the full session ID. Use `--name` outside Git.

**Rename only** with `resume --rename --rename-only` to preview and `resume --rename apply --rename-only` to apply. This bypasses both transfers and cleanup. Rex defaults to labels, transfers from idle sources to the preferred session in the same repository, and checking emptied sources. Run `resume --rename --cleanup-only --verbose` to inspect existing empty sessions without moving or renaming anything. Disable the default steps independently with `--labels=false`, `--move=false` or `--cleanup=false`. Transfers recheck revisions, destination and each split's process, directory and activity. Existing processes keep their old `REX_SESSION`. Rex 1.0.1 lacks conditional atomic deletion, so the organizer retains even empty sources and explains why. Detached blocks are always retained.

Reports show old and new names and transfer destinations. Success requires an acknowledgement and consistent independent read-back. Partial or unconfirmed writes return an error. No-op reports summarize skip reasons. Add `--verbose` for individual IDs. By default, explicit names from `new` and observed manual edits are protected. Review the preview, especially on first use when two lowercase words joined by a hyphen can look like a generated Rex name.

**Replace manual titles once.** Preview all eligible sessions, windows or tabs in the target terminal with `resume --rename --force --rename-only`. Run `resume --rename apply --force --rename-only` to apply. Manually named Rex sessions stay separate even after renaming. Without `--rename-only`, other Rex sessions can still exchange windows. If Rex reports a layout or label change during a forced run, preview again. `--force` is unavailable with `watch`, `new`, `--labels=false` or `--cleanup-only`.

### Other terminals

Inside Ghostty or another supported terminal, run `resume --rename` to preview and `resume --rename apply` to apply. Watch also works. Rex remains the default when the terminal is not recognized or when you use Rex-only options: `new`, `--model`, `--cleanup-only` or `--labels=false`. To target another terminal, add `--terminal wezterm`. Other values are `rex`, `tmux`, `kitty`, `ghostty`, `iterm2` and `terminal`. These adapters set project titles only. tmux requires explicit `--take-over-tmux` because renaming disables native automatic naming. kitty requires existing remote control authorization. macOS adapters need automation permission or the iTerm2 Python API. No permissions are enabled automatically. See [verification and requirements](docs/validation.md).

### Rex naming options

Organizer messages use Chinese, like the picker. The `language` setting controls generated names. Sessions take the project name. Windows keep usable native agent and terminal titles. Local keywords and project or agent names fill gaps by default.

```sh
resume --rename --rename-only --verbose        # count eligible windows locally
resume --rename --rename-only --model haiku    # preview using Claude Code
resume --rename apply --rename-only --model haiku
pi --list-models                              # use pi:provider/model in place of haiku
```

Only `--model` enables inference. Windows need both a missing title and a verified request that passes screening. The command reports when there are no eligible requests. Preview and apply call the model separately, so both can incur charges and the proposed names can differ. The selected CLI receives up to 12 verified, screened requests of 8–180 characters per batch. Screening can miss sensitive information. One-shot commands wait up to 20 seconds for one batch.

Add `--force` to `--model` to refresh cached titles as well. An existing model title for the same request stays in place until a valid replacement arrives. With more than 12 candidates, the command reports how many remain. Repeat the same `apply` command to continue in window ID order. Only a successful apply with at least one accepted answer advances the batch. Preview leaves it unchanged.

Watch applies local changes first and checks each result against the current window and request. Applied runs track label hashes, successful request hashes and the next window ID for a forced refresh in `~/.local/state/rex-rename/labels.json`. A preview does not save results. A new run can retry a failed request. Watch avoids retrying the same request in a loop.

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

In the picker, sessions of the current project come before others in the lists ordered by recency: the initial list, and matches of equal strength. A stronger match elsewhere still wins, and BM25 order is unchanged. A project is a repository with all its worktrees (deleted ones too, in the [recognised locations](#what-happens-on-resume)), or the current directory outside Git. Opened from your home directory, the picker orders by recency alone. `--json` and piped output ignore the current directory; use `dir:` for path text or `--json project:.` for Git membership.

### Optional: Jev reranking

[Jev](https://docs.typesafe.ai) can pick the best match among the top 40 local results:

```bash
export RESUME_JEV_URL=https://api.typesafe.ai   # or a compatible gateway
export RESUME_JEV_KEY=…
export RESUME_JEV_MODEL=jev-latest              # default
export RESUME_JEV_DELAY=300ms                   # default; any duration such as 1s, or manual
```

In the picker, local results show up at once and Jev reorders them after you stop typing for `RESUME_JEV_DELAY`. Typing, moving the cursor or marking a session cancels it, so the list never changes while you are choosing. Choosing `rank=manual` in `resume onboard` limits Jev ranking to Ctrl-R and keeps scripted searches local. Setting `RESUME_JEV_DELAY=manual` alone only affects the picker; ordinary `--json` and piped searches may still use Jev for multi-word queries. The extended JSON modes above stay local.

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

[fast-resume](https://github.com/angristan/fast-resume) does the same job for the same 14 agents, also with typo tolerance and filters. It also installs from Nix or npm, which `resume` does not. `resume` adds:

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
- Ordinary search omits tool output. Separate call and attachment search cover [recognized formats](docs/sources.md).
- Session formats are undocumented and can change with any agent release.

## Development

```bash
go test ./...   # uses a temporary HOME and fake agents
./release.sh v1.2.3 notes.md   # maintainers: test, build and publish from this machine
```

MIT. Agent databases are read with [modernc.org/sqlite](https://gitlab.com/cznic/sqlite). The locations and formats of the newer agents were learned from [fast-resume](https://github.com/angristan/fast-resume) (MIT). Independent project, not affiliated with the agents or services named here.
