package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"golang.org/x/term"
)

const setupHelp = `resume onboard                    查看当前设置、用法和可选功能
resume onboard </dev/null        只看当前设置
resume onboard --json            给助手读取状态；可与 --set 一起使用，返回保存后的状态
resume onboard --jev-key         在本机终端隐藏输入 TypeSafe 的 Jev API token，保存时不联网
resume onboard --week            在本机列出当前 Git 项目近 7 天的会话（最多 20 条）
resume onboard --set rank=local|manual|auto
resume onboard --set suggest=local|gemma4|jev
resume onboard --set archive=/归档目录 或 archive=off
resume onboard --set recap=install   安装项目回顾技能；可选 recap=shared（Codex / Pi）、recap=claude、recap=agy
resume onboard --set pi=install      让 Pi 自动记录分支
resume onboard --set agy=install     让 agy 自动记录分支

Jev 是可选的联网排序服务，会收到搜索词和会话片段，可能收费。
manual：只在搜索列表按 Ctrl-R 时发送排序请求。脚本搜索只用本机排序。
local：搜索词和会话留在本机，Jev 联想也会关闭。
选择 Jev 联想且已启用 Jev 排序时，按 Ctrl-Y 会把正在输入的内容发给 Jev。
自定义服务请在交互界面设置地址和密钥。只想在本机搜一次：RESUME_JEV_URL= resume 登录 白屏
异步召回单独选择。resume --recall 只在本机查找，--recall --jev 允许发送有歧义的候选摘录，可能收费。`

type setupRow struct {
	id, code, name, state, tip string
	choices                    []setupChoice
}

type setupChoice struct {
	label, action, tip string
	agents             []string
}

func (r setupRow) usesLocalFallback() bool {
	switch r.code {
	case "offline", "missing_model", "missing_curl", "jev_disabled":
		return r.id == "suggest"
	}
	return false
}

const (
	askRecap   = "在项目目录重开助手，问「帮我回顾这个项目最近 7 天的进展和下一步」。"
	recapRisk  = "助手使用云端模型时，会把相关对话发给模型服务商。"
	remoteTip  = "Jev 是联网排序服务，会收到搜索词和会话片段，可能收费。"
	manualTip  = "只有在搜索列表按 Ctrl-R 时才发送。用命令直接查找时只在本机排序。"
	trySuggest = "试一试：运行 resume，输入「登录」，按 Ctrl-Y 看建议，按 Tab 填入。"
)

func ollamaInstall() string {
	if _, err := exec.LookPath("ollama"); err == nil {
		return "cli"
	}
	for _, dir := range []string{"/Applications", home + "/Applications"} {
		if exists(dir + "/Ollama.app/Contents/Info.plist") {
			return "app"
		}
	}
	return "not_found"
}

// Check the same loopback service used by Ctrl-Y. Never start a model or pull weights.
func ollamaStatus(interactive bool) (code, state, tip string) {
	if _, err := exec.LookPath("curl"); err != nil {
		return "missing_curl", "首选 Ollama · 缺少 curl，暂用历史和收藏", "请先安装 curl。当前用历史和收藏联想。"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	var tags struct{ Models []struct{ Name string } }
	check := "运行 resume onboard --json 重新检查连接。"
	if interactive {
		check = "按 R 重新检查。"
	}
	if localAI(ctx, "tags", nil, &tags) != nil || tags.Models == nil {
		state, start := "已安装，服务未连接", "请在另一个终端运行 ollama serve。"
		switch ollamaInstall() {
		case "app":
			start = "请打开 Ollama 应用。"
		case "not_found":
			state = "未检测到安装"
			start = "请先安装 Ollama 并打开应用。\nhttps://ollama.com/download"
		}
		return "offline", "首选 Ollama · " + state + "，暂用历史和收藏", start + "\n启动后" + check
	}
	for _, model := range tags.Models {
		if model.Name == localGemma {
			return "model_found", "本机 Ollama · 已找到模型", "已找到 " + localGemma + "。按 Ctrl-Y 时才会调用模型。\n" + trySuggest
		}
	}
	return "missing_model", "首选 Ollama · 缺少模型，暂用历史和收藏", "已连接 Ollama。运行 ollama pull " + localGemma + " 下载模型。\n下载后" + check
}

func recapChoices() []setupChoice {
	choices := []setupChoice{
		{label: "只看本机清单 · 无需安装", action: "week", tip: "用 ↑↓ 预览安装位置和提问示例。选中未安装的助手后，按回车安装。\n" + recapRisk},
	}
	add := func(agent, action, dest string, ready bool, ids ...string) {
		label, tip := agent+" · 未安装", "安装回顾技能会保留已有文件。\n安装位置  "+dest+"/skills/resume-context/\n安装后，"
		if ready {
			label, action, tip = agent+" · 已安装", "ready", ""
		}
		choices = append(choices, setupChoice{label: label, action: action, tip: tip + askRecap + "\n" + recapRisk, agents: ids})
	}
	shared := skillAt(home + "/.agents")
	codex, pi := shared || skillAt(codexDir()), shared || skillAt(piBase())
	if codex == pi {
		add("Codex 或 Pi", "recap=shared", "~/.agents", codex, "codex", "pi")
	} else {
		add("Codex", "recap=shared", "~/.agents", codex, "codex")
		add("Pi", "recap=shared", "~/.agents", pi, "pi")
	}
	dest := "~/.claude"
	if claudeSkillDir() != home+"/.claude" {
		dest = "$CLAUDE_CONFIG_DIR"
	}
	add("Claude Code", "recap=claude", dest, skillAt(claudeSkillDir()), "claude")
	add("agy（Antigravity）", "recap=agy", "~/.gemini/config", skillAt(home+"/.gemini/config"), "agy")
	return choices
}

func (cfg settings) setupRows(interactive bool) []setupRow {
	var rows []setupRow
	add := func(id, code, name, state, tip string, choices ...setupChoice) {
		rows = append(rows, setupRow{id, code, name, state, tip, choices})
	}
	search := "resume"
	if jevURL != "" {
		search = "RESUME_JEV_URL= resume"
	}
	example := func(label, query, tip string) setupChoice {
		return setupChoice{label: label, action: "search=" + query, tip: search + " " + query + "\n" + tip}
	}
	add("search", "ready", "找回会话", "只在本机搜索", "在终端运行 "+search+" 登录 白屏，把「登录 白屏」换成你记得的词。",
		example("记得几个词", "登录 白屏", "把「登录 白屏」换成你记得的词，用空格隔开。用 ↑↓ 预览，回车接着聊。"),
		example("只记得是昨天", "date:yesterday", "列出昨天的会话，按 ↑↓ 预览。"),
		example("只记得用过哪个助手", "agent:codex", "把 codex 换成 claude、pi 或 agy，找对应助手的会话。"))
	recapCode, recapState := "missing_skill", "近 7 天的会话 · 助手总结未设置"
	if hasSkill() {
		recapCode, recapState = "skill_found", "近 7 天的会话 · 已找到回顾技能"
	}
	add("recap", recapCode, "回顾项目", recapState, "在项目的 Git 仓库里运行 resume onboard --week，查看近 7 天的会话。\nCodex 和 Pi 共用 recap=shared，Claude Code 用 recap=claude，Antigravity 用 recap=agy。\n装好回顾技能后，"+askRecap+"\n"+recapRisk, recapChoices()...)
	rankCode, rank, tip := "local", "仅本机 · 搜索内容不外发", "想把相关对话排在前面？可以手动或自动联网排序。\n"+remoteTip
	addr, _ := cfg.service()
	if interactive && jevURL == "" {
		tip = "回车查看联网排序的发送范围和费用提示。"
	}
	if addr != "" && jevURL == "" {
		tip += "已记住服务地址。"
	}
	if jevURL != "" {
		rankCode, rank, tip = "auto", "Jev · 自动排序", remoteTip+"\n输入多个词后，停下打字就会自动排序。"
		if jevManualOnly {
			rankCode, rank, tip = "manual", "Jev · 按 Ctrl-R 排序", remoteTip+"\n"+manualTip
		} else if jevDelay == "manual" {
			rankCode, rank, tip = "manual_picker", "Jev · 列表手动，脚本自动", remoteTip+"\n终端设置只让搜索列表等你按 Ctrl-R。脚本搜多个词时仍可能自动发送。\n想让脚本只在本机搜，请选「按 Ctrl-R 才联网排序（Jev）」。"
		} else if wait, err := time.ParseDuration(jevDelay); err != nil || wait < 0 {
			rankCode, rank, tip = "invalid_delay", "等待时间有误", "请把 RESUME_JEV_DELAY 设为 300ms 或 manual。"
		}
		tip += "\n可在这里选「测试 Jev 排序」，用示例检查连接。"
	}
	remote := remoteTip
	if suggestMode == "jev" {
		remote += "按 Ctrl-Y 联想时也会发送你正在输入的内容。"
	}
	choices := []setupChoice{
		{label: "只在本机搜", action: "rank=local", tip: "搜索词和对话都留在本机。\n联网排序会发送搜索词和会话片段，可能收费。"},
		{label: "按 Ctrl-R 才联网排序（Jev）", action: "rank=manual", tip: remote + "\n" + manualTip},
		{label: "自动联网排序（Jev）", action: "rank=auto", tip: remote + "\n输入多个词后，停下打字就会发送。用命令直接搜多个词也会发送。"},
	}
	if _, ok := os.LookupEnv("RESUME_JEV_URL"); !ok {
		if addr == "" {
			if !interactive {
				tip += "\n请在 resume onboard 的「搜索排序」中填写服务地址和可选密钥。"
			}
			choices = append(choices, setupChoice{label: "仅保存地址和密钥，暂不开启联网", action: "service", tip: "先保存 Jev 的连接信息，搜索仍在本机进行。"})
		} else {
			choices = append(choices, setupChoice{label: "修改 Jev 地址和密钥", action: "service", tip: "更新地址和密钥，保留当前排序方式。\n" + remote})
		}
	} else if addr == "" {
		tip += "\n终端已关闭 Jev。要启用，请先运行 unset RESUME_JEV_URL。"
	} else {
		tip += "\n地址来自终端的 RESUME_JEV_URL。"
	}
	if jevURL != "" {
		choices = append(choices, setupChoice{label: "测试 Jev 排序（可能收费）", action: "test", tip: "回车会向已设置的 Jev 服务发送一次测试请求，可能收费。\n只用「登录 白屏」和两段虚构对话，真实会话留在本机。"})
	}
	add("rank", rankCode, "搜索排序", rank, tip, choices...)
	suggestCode, suggest, suggestTip := "local", "本地历史和收藏", "记不全关键词？按 Ctrl-Y 看建议，或改用本机模型 Ollama（gemma4）。"
	ollamaTip := "按 Ctrl-Y 时才调用本机模型 " + localGemma + "。保存偏好不会下载模型。"
	switch suggestMode {
	case "gemma4":
		suggestCode, suggest, ollamaTip = ollamaStatus(interactive)
		suggestTip = ollamaTip
		if suggestCode == "offline" {
			suggestTip += "缺少模型时会显示下载命令。"
			ollamaTip += "\n连接后若缺少模型，运行 ollama pull " + localGemma + "。"
		}
	case "jev":
		suggestCode, suggest = "jev", "Jev · 按 Ctrl-Y 发送"
		suggestTip = "按 Ctrl-Y 会把正在输入的内容发给 Jev，可能收费。\n" + trySuggest
		if jevURL == "" {
			suggestCode, suggest = "jev_disabled", "Jev 未启用，使用本地联想"
			suggestTip = "在「搜索排序」启用 Jev 后，按 Ctrl-Y 会发送输入内容，可能收费。\n" + trySuggest
		}
	}
	if os.Getenv("RESUME_SUGGEST") != "" {
		add("suggest", suggestCode, "输入联想", suggest, suggestTip+"\n终端指定了联想方式。要修改，请先运行 unset RESUME_SUGGEST。")
	} else {
		jevTip := "按 Ctrl-Y 时，Jev 会收到输入内容，可能收费。历史和收藏留在本机。"
		if jevURL == "" {
			jevTip += "\n请先去「搜索排序」启用 Jev。"
		}
		add("suggest", suggestCode, "输入联想", suggest, suggestTip,
			setupChoice{label: "用历史和收藏", action: "suggest=local", tip: "只在本机找以前用过的词和收藏的搜索条件。\n" + trySuggest},
			setupChoice{label: "用本机模型补全（Ollama）", action: "suggest=gemma4", tip: ollamaTip},
			setupChoice{label: "联网筛选建议（Jev，发送输入内容）", action: "suggest=jev", tip: jevTip})
	}
	archCode, arch := "off", "未添加"
	if archive != "" {
		archCode, arch = "missing_manifest", "找不到归档清单"
		if hasManifest(archive) {
			archCode, arch = "ready", "已找到归档清单"
		}
	}
	if os.Getenv("RESUME_ARCHIVE") != "" {
		add("archive", archCode, "归档会话", arch, "目录来自终端的 RESUME_ARCHIVE。要换目录，请先运行 unset RESUME_ARCHIVE。")
	} else {
		add("archive", archCode, "归档会话", arch, "把旧会话移到硬盘上了？填入含 MANIFEST.tsv 的目录，下次搜索就会一起查。",
			setupChoice{label: "指定目录", action: "archive", tip: "填写归档目录的完整路径。"}, setupChoice{label: "停止搜索归档", action: "archive=off", tip: "只改变搜索范围，硬盘上的原文件会保留。"})
	}
	add("branches", "built_in", "记录分支", "Claude Code 和 Codex 自动记录", "以后回到旧会话时，resume 会用当时的分支找回工作目录。")
	for _, a := range []struct {
		bin, name, path string
		installed       bool
	}{{"pi", "Pi", "Pi 的 extensions/resume.ts", hasPiHook()}, {"agy", "agy", "~/.gemini/config/hooks.json 的 resume 项", hasAgyHook()}} {
		if a.installed {
			add(a.bin, "configured", a.name+" 分支", "已配置", "设置已写好。重开助手后，新会话会记录所在分支。")
		} else if _, err := exec.LookPath(a.bin); err == nil {
			add(a.bin, "available", a.name+" 分支", "可自动记住 Git 分支", "让 "+a.name+" 记住每次对话用的代码分支，方便回到当时的工作目录。",
				setupChoice{label: "开启分支记录", action: a.bin + "=install", tip: "写入 " + a.path + "。重开助手后，会话开始和结束时会在本机运行 resume --hook。"})
		}
	}
	app := here()
	switch app {
	case "Rex":
		add("windows", app, "整理窗口", app+" · 可预览按项目分组", "窗口太多分不清？运行 resume --rename 先看按项目整理后的样子。")
	case "tmux", "Ghostty", "iTerm2", "Terminal", "WezTerm", "kitty":
		add("windows", app, "整理窗口", app+" · 可预览新标题", "先预览窗口标题：resume --rename --terminal "+strings.ToLower(app))
	default:
		add("windows", "unknown", "整理窗口", "未识别终端", "运行 resume --rename --help 查看支持的终端。")
	}
	return rows
}

func (c settings) change(action string) (settings, error) {
	name, value, ok := strings.Cut(action, "=")
	if !ok || value == "" {
		return c, errors.New(setupHelp)
	}
	old := c
	switch name {
	case "rank":
		if value != "local" {
			if addr, _ := c.service(); addr == "" {
				return c, errors.New("请在 resume onboard 的「搜索排序」里填 Jev 服务地址")
			}
			if value == "auto" && os.Getenv("RESUME_JEV_DELAY") == "manual" {
				return c, errors.New("终端指定了排序时间。先运行 unset RESUME_JEV_DELAY，再打开设置")
			}
		}
		c.Rank = value
	case "suggest":
		if os.Getenv("RESUME_SUGGEST") != "" {
			return c, errors.New("终端指定了联想方式。先运行 unset RESUME_SUGGEST，再打开设置")
		}
		if value == "jev" && jevURL == "" {
			return c, errors.New("请先在「搜索排序」里启用 Jev")
		}
		c.Suggest = value
	case "archive":
		if os.Getenv("RESUME_ARCHIVE") != "" {
			return c, errors.New("终端指定了归档目录。先运行 unset RESUME_ARCHIVE，再打开设置")
		}
		c.Archive = ""
		if value != "off" {
			if strings.HasPrefix(value, "~/") {
				value = home + value[1:]
			}
			c.Archive = filepath.Clean(value)
			if !filepath.IsAbs(c.Archive) || !hasManifest(c.Archive) {
				return c, errors.New("找不到 MANIFEST.tsv，请填写包含这份清单的目录的完整路径")
			}
		}
	case "recap", "pi", "agy":
		if name == "recap" && (value == "shared" || value == "claude" || value == "agy") {
			base := home + "/.agents"
			if value == "claude" {
				base = claudeSkillDir()
			} else if value == "agy" {
				base = home + "/.gemini/config"
			}
			if skillAt(base) {
				return c, nil
			}
			return c, installBundled(base+skillSuffix, skill)
		}
		if value != "install" {
			return c, errors.New(setupHelp)
		}
		switch name {
		case "recap":
			if !hasSkill() {
				return c, installBundled(home+skillFile, skill)
			}
		case "pi":
			if !hasPiHook() {
				return c, installBundled(piBase()+"/extensions/resume.ts", piHook)
			}
		case "agy":
			return c, installAgyHook()
		}
		return c, nil
	default:
		return c, errors.New(setupHelp)
	}
	return c, c.save(old)
}

func weekDir() (string, error) {
	dir, err := os.Getwd()
	if err == nil && commonDir(dir) == "" {
		return "", errors.New("请进入项目的 Git 仓库，再运行 resume onboard --week")
	}
	return dir, err
}

// Resolve the project before indexing so an invalid working directory stays read-only.
func browseIndex(x *index, week bool) (*index, query, error) {
	var q query
	var dir string
	var err error
	if week {
		if dir, err = weekDir(); err != nil {
			return x, q, err
		}
	}
	if x == nil {
		if x, err = openIndex(); err != nil {
			return nil, q, err
		}
	}
	x, err = x.refresh(nil)
	if err == nil && week {
		q = parseQuery("date:<7d", time.Now())
		opts := jsonOptions{project: dir}
		err = opts.scope(&q)
	}
	return x, q, err
}

func projectWeek() error {
	x, q, err := browseIndex(nil, true)
	if err != nil {
		return err
	}
	found := x.searchMode(q, 20, false)
	if len(found) == 0 {
		fmt.Println("这个项目近 7 天没有找到会话。运行 resume 查看全部项目。")
		return nil
	}
	fmt.Println("本项目近 7 天的会话 · 最多 20 条")
	for _, s := range found {
		title := strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, s.title)
		fmt.Printf("%s  %s  %s\n", when(s.t), s.agent, oneLine(title))
	}
	fmt.Println("想接着聊？运行 resume，输入标题里的几个词，选中会话后按回车。")
	return nil
}

// Explicit allowlist: settings can contain private endpoints, credentials and paths.
func (cfg settings) writeStatus() error {
	type feature struct {
		Code      string   `json:"code"`
		Label     string   `json:"label"`
		State     string   `json:"state"`
		Next      string   `json:"next"`
		Set       []string `json:"set,omitempty"`
		Model     string   `json:"model,omitempty"`
		Fallback  string   `json:"fallback,omitempty"`
		Effective string   `json:"effective,omitempty"`
		OllamaCLI *bool    `json:"ollama_cli_found,omitempty"`
		Install   string   `json:"ollama_installation,omitempty"`
	}
	features := make(map[string]feature)
	addr, key := cfg.service()
	source := "none"
	if _, ok := os.LookupEnv("RESUME_JEV_URL"); ok {
		source = "environment"
	} else if addr != "" {
		source = "settings"
	}
	for _, row := range cfg.setupRows(false) {
		f := feature{Code: row.code, Label: row.name, State: row.state, Next: row.tip}
		if row.id == "suggest" {
			f.Effective = "local"
			if row.code == "jev" || row.code == "model_found" {
				f.Effective = suggestMode
			}
			if suggestMode == "gemma4" {
				f.Model = localGemma
				f.Install = ollamaInstall()
				found := f.Install == "cli"
				f.OllamaCLI = &found
			}
			if row.usesLocalFallback() {
				f.Fallback = "local"
			}
		}
		for _, choice := range row.choices {
			a := choice.action
			switch {
			case a == "archive":
				a = "archive=<directory>"
			case !strings.Contains(a, "=") || strings.HasPrefix(a, "search="):
				continue
			case a == "suggest=jev" && jevURL == "", a == "rank=auto" && os.Getenv("RESUME_JEV_DELAY") == "manual":
				continue
			case (a == "rank=manual" || a == "rank=auto") && addr == "":
				continue
			}
			f.Set = append(f.Set, a)
		}
		features[row.id] = f
	}
	shared := skillAt(home + "/.agents")
	return json.NewEncoder(os.Stdout).Encode(map[string]any{
		"commands": map[string][]string{
			"check": {"resume", "onboard", "--json"},
			"set":   {"resume", "onboard", "--set", "<value>", "--json"},
		},
		"features": features,
		"saved":    map[string]string{"rank": cfg.Rank, "suggest": cfg.Suggest},
		"skills": map[string]bool{
			"codex":  shared || skillAt(codexDir()),
			"pi":     shared || skillAt(piBase()),
			"claude": skillAt(claudeSkillDir()),
			"agy":    skillAt(home + "/.gemini/config"),
		},
		"jev_configured":     addr != "",
		"jev_key_configured": addr != "" && key != "",
		"jev_source":         source,
	})
}

// 让助手发起设置，密钥只经过用户本机的终端。自定义服务需在交互界面确认地址。
func setupJevKey(cfg settings) error {
	const endpoint = "https://api.typesafe.ai"
	if _, ok := os.LookupEnv("RESUME_JEV_URL"); ok {
		return errors.New("终端已指定 RESUME_JEV_URL，请在同一环境配置 RESUME_JEV_KEY 或先取消地址覆盖")
	}
	if cfg.URL != "" && cfg.URL != endpoint {
		return errors.New("已设置自定义地址，请在 resume onboard 的「搜索排序」中确认地址并修改密钥")
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return errors.New("请在本机交互终端运行 resume onboard --jev-key，密钥只在隐藏输入框填写")
	}
	s, err := openScreen()
	if err != nil {
		return err
	}
	key, err := s.setupInput("Jev API token · "+endpoint+"\n确认后替换密钥，明文保存在仅你可读的 ~/.config/resume/settings.json。请勿把密钥发到聊天。", true)
	s.close()
	if err != nil {
		return err
	}
	if key == "" || strings.ContainsFunc(key, unicode.IsSpace) {
		return errors.New("请输入完整的 Jev API token，原设置已保留")
	}
	old := cfg
	if cfg.URL == "" {
		cfg.URL, cfg.Rank = endpoint, "local"
	}
	cfg.Key = key
	if err := cfg.save(old); err != nil {
		return err
	}
	fmt.Println("Jev 密钥已保存，尚未联网验证。")
	return nil
}

func onboard(args []string) error {
	if len(args) == 1 && args[0] == "--help" {
		fmt.Println(setupHelp)
		return nil
	}
	cfg, err := readSettings()
	if err != nil {
		return err
	}
	cfg.apply()
	if len(args) == 1 && args[0] == "--jev-key" {
		return setupJevKey(cfg)
	}
	if len(args) == 1 && args[0] == "--week" {
		return projectWeek()
	}
	asJSON := len(args) > 0 && args[0] == "--json"
	if asJSON {
		args = args[1:]
	} else if len(args) == 3 && args[2] == "--json" {
		asJSON, args = true, args[:2]
	}
	if len(args) > 0 {
		if len(args) != 2 || args[0] != "--set" {
			return errors.New(setupHelp)
		}
		cfg, err = cfg.change(args[1])
		if err != nil {
			return err
		}
		cfg.apply()
		if !asJSON {
			fmt.Println("已保存。")
		}
	}
	if asJSON {
		return cfg.writeStatus()
	}
	if len(args) == 0 && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) {
		s, err := openScreen()
		if err != nil {
			return err
		}
		summary, picker, err := s.setup(cfg)
		s.close()
		fmt.Print(summary)
		if err == nil && picker != nil {
			return picker.resumePicked()
		}
		return err
	}
	fmt.Println("resume · 当前设置")
	for _, row := range cfg.setupRows(false) {
		fmt.Printf("%s：%s\n  %s\n", row.name, row.state, row.tip)
	}
	return nil
}
