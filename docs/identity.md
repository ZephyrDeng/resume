# Picker marks and colors

The picker pairs each agent identifier with a two-cell PNG in the filter bar, session list and preview. The 14 PNGs are bundled unchanged from [fast-resume 2.17.0](https://github.com/angristan/fast-resume/tree/b7a17413e210824c32f3143c1cd7cc1cd3c5440d/assets/agents). The filenames `antigravity.png` and `copilot-cli.png` become `agy.png` and `copilot.png` to match the filter names. The upstream MIT notice is in [LICENSE](../LICENSE). Product marks belong to their respective owners.

The picker and `resume onboard` share the same icons and text fallbacks. The guide checks terminal support once and reuses the result across search, project history and agent settings.

Rex, Ghostty and kitty must acknowledge a [Kitty graphics query](https://sw.kovidgoyal.net/kitty/graphics-protocol/) before resume sends any PNG data. iTerm2 and WezTerm use [inline images](https://iterm2.com/documentation-images.html). Both interfaces use text in other terminals, inside tmux or GNU Screen, and with `NO_COLOR` or `RESUME_ASCII=1`.

## Text fallbacks and colors

The Codex and pi text marks come from their terminal interfaces. Setting `RESUME_ASCII=1` uses the name alone for pi. Codex already uses ASCII. The other entries show the agent name alone in text mode.

| Agent | Source and treatment |
|---|---|
| Claude Code | [Anthropic brand palette](https://github.com/anthropics/skills/blob/main/skills/brand-guidelines/SKILL.md). Orange accent from `#D97757`. Text only. |
| Codex | [OpenAI Codex terminal header](https://github.com/openai/codex/blob/c38deaad741577294d6fc4769532ec6c3d07dc79/codex-rs/tui/src/history_cell/snapshots/codex_tui__history_cell__tests__session_header_halfwidth_directory.snap). Literal `>_` text prompt in neutral foreground. No artwork or code copied. See [source license](https://github.com/openai/codex/blob/main/LICENSE) and [brand guidelines](https://openai.com/brand/). |
| pi | [Official pi CLI pixel grid](https://github.com/earendil-works/pi/blob/faee5c8dc0c64bc4b9bbcafe69f601375aa41467/packages/coding-agent/src/modes/interactive/components/pi-logo.ts). The two Braille cells preserve its four rows, left to right, as `1110 / 1010 / 1101 / 1001`. One foreground per label, coral on dark and blue on light, from the same file. [MIT notice](https://github.com/earendil-works/pi/blob/faee5c8dc0c64bc4b9bbcafe69f601375aa41467/LICENSE) included in [LICENSE](../LICENSE). |
| Antigravity | Blue from the [full color press icon](https://antigravity.google/press). [Google guidance](https://about.google/brand-resource-center/guidance/) supports plain text references. |
| Cursor | Neutral text consistent with the [light and dark variants](https://cursor.com/brand). No cube conversion. |
| Grok | Neutral text. No verified terminal mark for redistribution on the [product site](https://grok.com/). |
| Copilot CLI and Copilot in VS Code | Purple from [GitHub’s Copilot identity](https://brand.github.com/brand-identity/copilot). Names distinguish the integrations. No altered lockup. |
| OpenCode | Neutral grays from [brand guidelines](https://opencode.ai/brand). A single row cannot reproduce the required 4 × 5 grid and shade. |
| Crush | Violet from the [default Charple theme](https://github.com/charmbracelet/crush/blob/main/internal/ui/styles/themes.go). No art reused under its [source license](https://github.com/charmbracelet/crush/blob/main/LICENSE.md). |
| Kimi | Blue from the [Kimi brand book](https://www.kimi.com/en/resources/kimi-brand). No logo license assumed. |
| Hermes | Gold from the [official terminal banner](https://github.com/NousResearch/hermes-agent/blob/main/hermes_cli/banner.py). Full banner too wide for a label. |
| Vibe | Orange from [Mistral](https://mistral.ai/brand/). No alteration of the multicolor symbol. |
| fx | Neutral text per the [black and white asset](https://github.com/vercel-labs/fx/blob/main/src/core/auth/callback_logo_shapes.txt). No one-line vector conversion. |

The 256-color palette approximates the source hues and changes brightness for contrast. Low-color terminals and `NO_COLOR` use emphasis and text. These references identify supported tools. They imply no vendor endorsement.
