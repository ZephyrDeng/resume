# Calls and attachments

The two readers have different lifecycles. The normal index adds a fourth body field for call metadata, separate from prompts, replies and turn boundaries. Schema 10 rebuilds older indexes once to record project membership and identify subagents. Structured message inspection reads the selected source directly. See the [JSON contract](../README.md#project-history-and-stable-json-contract). Only an explicit filter searches calls. The picker and `--show` identify these excerpts with `tool call`. Matching a call cannot establish what it returned or whether it ran successfully.

`--images` uses its own source readers, private SQLite cache and lock. No image scans run during text indexing, search, recovery or terminal naming. The table describes recognized data shapes, with synthetic fixtures for media adapters. Real installations can use different versions of each format.

| Agent | Operation sources | Attachment sources |
|---|---|---|
| Claude Code | Assistant `tool_use` with matching session | User content and nested `tool_result` images, including Base64 |
| Codex | Rollout `response_item.function_call` and JSON arguments | User `input_image`, local images, structured function output images and user events |
| pi | Assistant `toolCall` | Images in user and `toolResult` messages |
| Antigravity | Planner tool calls in the SQLite reader | User input steps in conversation databases. Text-only exports contain no equivalent pixels |
| Cursor CLI | Assistant `tool-call` in JSON blobs | Structured user or tool blob content. Legacy binary messages are skipped |
| Grok | ACP `tool_call` kind and raw input, excluding updates | ACP user image chunks with local session binding |
| Copilot CLI | Top-level `tool.execution_start` | File and blob attachments on user messages |
| Copilot in VS Code | Serialized tool invocation ID only | Image variables on requests, including replayed JSONL. Unresolvable handles produce placeholders |
| OpenCode | SQLite v1 assistant tool parts with input | v1 file parts and tool attachments, structured v2 content. Older JSON layouts and unrecognized v2 calls are skipped |
| Crush | Assistant `tool_call` parts | Structured binary parts in message rows |
| Kimi | Main wire messages with OpenAI-style calls | Main `context.append_message` content |
| Hermes | Assistant `tool_calls` where present | Session-bound JSON message parts, including tagged JSON |
| Vibe | Legacy assistant `tool_calls` | Legacy `messages.jsonl` content. The unified event format lacks a verified equivalent in this reader |
| fx | Committed turn execution steps | User snapshots in the session's `images/` directory with a matching SHA-256 |

No scraping of Markdown links, guessed paths or raw tool results. Source IDs are preserved where available. A line, request, row or step locator substitutes for a missing message ID. Event and transcript records can represent the same picture. Each occurrence remains locatable, while derived features are shared by SHA-256 of decoded bytes. An inaccessible reference has no invented pixels or hash. Remote URLs are neither fetched nor written to results.

## Storage and privacy

- The tool reader allows a small set of operation parameters. Bodies, environment maps, stdin and diffs are excluded. Oversized input, suspicious arguments or credential patterns are dropped or masked. A session can contribute at most 32 KiB, a call 2 KiB and an argument 1 KiB. These checks cannot catch all secrets. Jev's transcript candidates exclude the tool field.
- Image records are read serially, with up to 256 references per source unit, 16 MiB per supported JSONL record, 8 MiB per decoded file and 12 million pixels. PNG, JPEG, GIF and WebP have decoders. A missing path, remote handle or unsupported encoding stays unavailable. Oversized records can stop that source and produce a warning. Source logs and databases are opened read-only.
- `--images --session PREFIX --json` returns matching references, including the original file, message and locator. A path is rechecked on subsequent scans. `--refresh` ignores source stamps. Cached OCR, captions, fingerprints and embeddings may outlive the source and contain private data. Remove `~/.cache/resume/images/` when no scan is running to discard them. Image bytes and Base64 are not stored there.
- `--ocr` runs local Tesseract, once per uncached readable hash until a failure, with a ten-second process timeout. The default language is `eng`. Changing the language requires clearing cached OCR. `--similar` combines a 64-bit difference hash with sampled color. It is sensitive to cropping and can confuse similar layouts.
- `--describe` uses the [Ollama generate API](https://docs.ollama.com/api/generate) with [Gemma 4 E4B](https://ollama.com/library/gemma4%3Ae4b). `--semantic` uses [embeddinggemma](https://docs.ollama.com/capabilities/embeddings) and cosine similarity on derived text. Supply a query and use `--ocr` or `--describe` if no derived text exists. These options use only the fixed loopback service on port 11434. They require installed models and never request a pull. Only enable them with a trusted local server.
- Suggestion mode keeps indexed terms, paths and favorite queries local. `RESUME_SUGGEST=jev` sends what you type plus built-in suggestions for a [Choice](https://docs.typesafe.ai/primitives/choice) decision. `RESUME_SUGGEST=gemma4` sends the typed query to local Ollama. A returned completion must start with the input. New edits cancel outstanding requests. Neither mode automatically accepts a suggestion.

## 中文速查

表中第二列为操作记录，第三列为附件记录。工具只索引经过筛查的操作元数据。保留调用不表示工具执行成功。格式未知、记录过大、来源不明确时跳过，无法读取的引用显示为不可用。Claude Code、pi、Codex 支持内联图片。旧版 Cursor 二进制、OpenCode 旧 JSON 和 Vibe 统一事件等未验证格式不做猜测性解析。

图片单独串行扫描，按内容去重计算，每个来源最多取 256 个引用。记录上限 16 MiB，图片上限 8 MiB 和 1200 万像素。保留原始会话和消息位置。缓存包含 OCR、描述和向量，源记录删除后可能仍存在。清空独立图片缓存可重新识别或切换 OCR 语言。相似图使用差异哈希和取样颜色，裁剪会影响排名。语义检索使用文字向量，需要先有 OCR 或描述。模型仅在显式选择时使用，请确认本机服务可信。
