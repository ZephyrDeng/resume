# v0.4.0 candidate verification

Tests ran on Debian 13, Linux amd64, Go 1.26.12, with five visible CPUs and a four-CPU quota. All session, terminal and model fixtures were synthetic or from the public LongMemEval-S corpus. No private session was sent to a model. The cloud runner had variable scheduling and filesystem latency. These values describe this host.

## Same-host comparisons

The two binaries used the same corpus and isolated index directories. The runner changes execution order on each question. Jev was disabled. Search timing includes startup and the filesystem refresh. Percentiles are in milliseconds. Top-1, top-5, top-10 and complete top-5 recall were equal across the two versions.

| 19,195 sessions and 470 questions | 70377bc p50 / p95 | Candidate p50 / p95 | Top 1 / 5 / 10 | All answers in top 5 |
|---|---|---|---|---|
| Full question | 103 / 287 | 105 / 279 | 29.4% / 50.6% / 58.5% | 30.4% |
| Three rare words | 117 / 268 | 118 / 275 | 22.6% / 44.9% / 53.2% | 25.3% |

Cold indexing took 21 seconds on the baseline and 18 seconds on the candidate. Text cache directories occupied 271,077,832 and 271,153,403 bytes respectively, including directory entries. This corpus contains conversations without tool calls. The last CLI pair used `ec37d8d`. The picker pair below includes the subsequent interactive search and rendering changes at `704351d`.

Both median CLI times were 1–2 ms higher on this run. The three-word p95 increased by 7 ms, while the full-question p95 fell by 8 ms. These measurements do not establish a zero-overhead guarantee.

An earlier paired run gave 97 / 231 vs 97 / 208 for full questions and 81 / 186 vs 79 / 184 for three words. An intermediate run showed a slower candidate tail for full questions at 92 / 287 vs 88 / 201. The CLI now skips picker-only explanation collection, and the source walk reserves space up front. Timing differences near the noise level should be interpreted with care.

| PTY, 148 × 36, 80 alternating pairs | 70377bc p50 / p95 | Candidate p50 / p95 |
|---|---|---|
| First frame with `holida` | 46.18 / 217.33 | 31.58 / 124.63 |
| Type `y` | 12.46 / 31.69 | 4.59 / 78.42 |
| First frame without a query | 26.89 / 58.39 | 27.31 / 56.63 |
| Paste `holiday` | 116.01 / 232.79 | 83.73 / 182.88 |

The single key had a higher p95 in the 80-pair run. An additional 140 alternating pairs with the same binaries and initial query measured 40.02 / 90.74 vs 30.09 / 92.39 for the first frame, then 11.71 / 54.86 vs 4.42 / 31.54 for the key. Median key response improved in both trials. The p95 change varied in direction.

First paint measures time until the first Claude label appears. The edit measurement waits 100 ms, drains pending updates, sends the keystroke or paste and waits for the query in the next frame. This measures picker output, excluding the time an emulator takes to paint pixels.

```sh
go build -o /tmp/resume-current .
go run ./bench -dir /tmp/resume-eval -previous /tmp/resume-previous -resume /tmp/resume-current
python3 bench/picker.py /tmp/resume-eval /tmp/resume-previous /tmp/resume-current -n 80
python3 bench/picker.py /tmp/resume-eval /tmp/resume-previous /tmp/resume-current -n 80 --empty
```

Build the previous binary from `70377bc` with the same toolchain. Use an empty evaluation directory for a cold index. The benchmark downloads the public dataset. On Linux the runner's reported high-water RSS can include the large parent process at fork, so the feature samples below use separate small launchers.

## Additional checks

- In a 42-pair development run, a fresh empty HOME took 11.52 / 16.61 before and 11.01 / 38.60 after. The 10-session English, Chinese and mixed query fixture returned the intended first session for all 42 searches on each binary, at 11.88 / 33.77 vs 12.16 / 19.58. A frequent single term on 19,195 sessions took 62.06 / 117.36 vs 49.85 / 84.57. Median child CPU time was 171.18 vs 121.82 ms and median peak RSS was 42.0 vs 41.4 MiB for that search.
- A synthetic Jev loopback server on a 10-session fixture measured 13.10 / 33.63 with Jev off and 39.41 / 64.74 with the mock enabled over 16 runs. One slow response fell back to local results after 3.11 seconds. These measurements describe client overhead and timeout handling. Inference quality was not evaluated.
- A separate image scan over 19,195 text sessions took 4.36 s cold and 761 / 997 ms warm, with about 25 MiB peak RSS. On 100 synthetic references to one image, real English Tesseract found the printed text, the cache held one content hash, and a warm example-image query took 24 / 99 ms over 24 runs. A loopback protocol fixture verified that duplicate images require one caption and one content embedding. No Ollama service or model was installed, and no large models were downloaded.
- Both versions under Linux `strace` had one exec and zero connects for `--json smoke`. Real `-o` recovery in a private tmux server had four execs and three local socket connects per version, zero internet connects. A stub Claude executable verified the working directory and exact resume ID.
- The [light screenshot](screens/light.png) came from XFCE Terminal under Xvfb. The [dark](screens/normal.png) and [monochrome](screens/plain.png) examples were refreshed after v0.4.0 by rendering the picker's pseudo-terminal output with xterm.js and Canvas. All three use synthetic CJK and English sessions. CLI tests drive the keyboard via a pseudo-terminal. Shell scripts were syntax checked and completion candidates exercised in Bash, Fish and Zsh.

### Synthetic operation search

Each session has a branch, one mixed-language prompt, a Bash call and a Read call. The fixture grew from 10 to 1,000 and then 3,000 sessions. Index time includes incremental indexing and one query. Each warm query ran twelve times and returned the correct first ID. A check for the output-only marker returned zero matches. Values are wall time in ms unless indicated. CPU time and peak RSS columns refer to the call-only query.

| Sessions | Index or refresh | Cache bytes | Calls p50 / p95 | Branch + tool + Chinese p50 / p95 | Mixed text p50 / p95 | CPU p50 / p95 | MiB p50 / p95 |
|---|---|---|---|---|---|---|---|
| 10 | 34.16 | 5,259 | 34.39 / 113.19 | 45.63 / 61.47 | 38.82 / 85.31 | 45.57 / 157.01 | 14.62 / 14.62 |
| 1000 | 291.75 | 482,331 | 22.56 / 26.67 | 19.22 / 29.32 | 19.63 / 42.17 | 42.02 / 53.92 | 14.62 / 14.62 |
| 3000 | 594.94 | 1,446,394 | 24.27 / 48.75 | 23.06 / 28.20 | 24.71 / 50.14 | 49.81 / 79.12 | 15.00 / 15.00 |

## Terminal checks

| Target | Environment and observed result |
|---|---|
| Rex 1.0.1 | Local Linux daemon. Two sessions. Label-only apply confirmed four renames, zero transfers and zero deletions. Normal apply confirmed one transfer and retained the empty source. A second apply had no changes. The independent cleanup audit retained the populated and empty sources. Partial acknowledgements, timeouts, read-back mismatches, stale layouts and detached blocks use fixtures. |
| tmux 3.5a | Real private server. Default protected native naming. Explicit takeover changed the window name and set automatic-rename to 0. A subsequent user title stayed intact. To return to native naming, use `tmux set-window-option -t @ID automatic-rename on`. |
| WezTerm 20240203 | Real Linux mux with a local shell. Read `tab_id`, `pane_id`, tty and override, set the [tab title](https://wezterm.org/cli/cli/set-tab-title.html) by ID and read it back. |
| kitty 0.51.1 | Real default configuration refused [remote control](https://sw.kovidgoyal.net/kitty/remote-control). No permissions were changed. Positive writes, title source, nested tmux, a concurrent edit and failed read-back used fixtures. Missing `title_overridden` skips the tab. |
| Ghostty 1.4+ | macOS only. [AppleScript dictionary](https://github.com/ghostty-org/ghostty/blob/main/macos/Ghostty.sdef) terminal ID, tty and name override. Real 1.4.0 on macOS with one tab: the tab was skipped outside a Git project, and apply inside one renamed it and confirmed the read-back. |
| iTerm2 | macOS only. Requires an authorized [Python API](https://iterm2.com/python-api/examples/tabtitle.html) and an interpreter with the iterm2 module available under `python3 -I`. Tab ID, session tty and titleOverride. Protocol fixture only. |
| Terminal.app | macOS only. AppleScript window ID plus tab tty and custom title. Protocol fixture only. |

Native adapters re-enumerate before writing, compare the binding and read back after the command. Terminals do not offer one transaction covering the process list, project directory and title. A late race can still produce an unconfirmed outcome. Use preview before applying. No native adapter transfers or deletes tabs.

## Packaging and remaining checks

Local `go vet ./...`, `go mod tidy -diff`, `go test -v -count=1 ./...` and `go test -race -count=1 ./...` passed. There were 85 top-level tests and no skips. The release workflow build commands produced Linux and macOS archives for amd64 and arm64. All four passed SHA-256 verification and Go build metadata inspection. The Linux amd64 executable reported the expected version. The other three platforms were cross-compiled only.

The release check fetched GitHub's latest release metadata. The README installation command downloaded and verified the existing v0.3.0 Linux x86-64 archive and printed v0.3.0. The candidate upgrade test used isolated Git tags and a local transport fixture with the workflow's real tarballs and SHA-256 files. It checked an offline download, corruption, parallel writers, interruption, backup, update, no update, rollback, opt-in background installation and the daily cache. There was no public candidate download or hosted macOS CI result in this run.

## 中文摘要

采用相同机器和同一份 LongMemEval-S 数据，交替运行基线和候选程序。上表为毫秒中位数与 p95。召回指标一致，云端长尾波动较大，不能据此承诺所有机器均无性能变化。Rex、tmux、WezTerm 使用真实 Linux 程序，kitty 只实测了拒绝权限。其余 macOS 自动化依赖协议模拟。OCR 使用真实 Tesseract。Jev 和 Gemma 的请求、取消与回退使用模拟服务，未评估真实模型质量。四个平台的构建不能替代 macOS 实机测试。正式发布仍需远程写入权限和托管 CI。
