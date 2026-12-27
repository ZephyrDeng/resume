package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"
	"unicode"
)

func (r setupRow) verb() string {
	if r.name == "更多设置" {
		return "展开"
	}
	if r.name == "找回会话" {
		return "打开本机搜索"
	}
	if r.name == "回顾项目" {
		return "查看近 7 天"
	}
	if len(r.choices) == 0 {
		return "看说明"
	}
	switch r.choices[0].action {
	case "pi=install", "agy=install":
		return "去开启"
	}
	return "查看选项"
}

func (c setupChoice) current() bool {
	switch c.action {
	case "rank=local":
		return jevURL == ""
	case "rank=manual":
		return jevURL != "" && jevManualOnly
	case "rank=auto":
		return jevURL != "" && jevDelay != "manual"
	case "suggest=local":
		return suggestMode == "" || suggestMode == "local"
	}
	return c.action == "suggest="+suggestMode
}

func (s *screen) setup(cfg settings) (summary string, picker *ui, err error) {
	var x *index
	rows := cfg.setupRows(true)
	const common = 4
	more := setupRow{"more", "", "更多设置", "归档会话、记录分支、整理窗口", "想查移动硬盘里的旧会话、记住代码分支，或整理终端窗口？回车展开。", nil}
	expanded := false
	at, choice := 0, -1
	saved := map[string]bool{}
	var note, example, preview string
loop:
	for {
		if picker != nil && !picker.done {
			picker.back = ""
			if err = picker.run(x); err != nil || picker.back == "" {
				break loop
			}
			note = ""
			if picker.back == "ctrl-s" {
				choice = 0
			} else {
				picker = nil
			}
		}
		title, back := "resume · 找回对话，接着聊", "退出"
		menu := rows[common:]
		if expanded {
			title, back = "resume · 更多设置", "返回"
		} else {
			menu = append(rows[:common:common], more)
		}
		row := menu[at]
		tip := row.tip
		hint := "回车" + row.verb()
		nav := "↑↓ 或数字选中   Esc " + back
		recheck := row.id == "suggest" && suggestMode == "gemma4"
		keep := false
		var shortcut, command string
		var labels []string
		selected := at
		if choice < 0 {
			switch row.name {
			case "找回会话":
				shortcut = "search="
				hint += "   按 → 选日期或助手"
				tip = "试试「登录 白屏」。输入即筛选，按回车会恢复选中的对话。"
			case "回顾项目":
				shortcut, command = "week", "resume onboard --week"
				hint += "   Ctrl-S 助手总结   C 退出并显示命令"
				tip = "清单只查当前 Git 项目。下次可用 resume onboard --week 直接查看。\n" + recapRisk
			default:
				if recheck {
					hint += "   按 R 重新检查"
				}
			}
			for _, r := range menu {
				label := r.name + strings.Repeat(" ", max(1, 12-width(r.name)-width(s.agentMark(r.id)))) + r.state
				labels = append(labels, label)
			}
		} else if len(row.choices) == 0 {
			title, hint, nav = row.name+" · "+row.state, "回车或 Esc 返回", ""
			labels = []string{"返回设置"}
			selected = 0
		} else {
			title = row.name + " · " + row.state
			if row.name == "回顾项目" {
				title = "回顾项目 · 为哪个助手设置总结功能？"
			}
			selected = choice
			for _, c := range row.choices {
				label := c.label
				switch {
				case row.usesLocalFallback() && c.action == "suggest=local":
					label += "  · 正在使用"
				case row.usesLocalFallback() && c.current():
					label += "  · 已选，尚未生效"
				case c.current():
					label += "  · 当前"
				}
				labels = append(labels, label)
			}
			c := row.choices[choice]
			recheck = recheck && c.action == "suggest=gemma4"
			tip = c.tip
			verb := "保存"
			switch c.action {
			case "suggest=jev":
				if jevURL == "" {
					verb = "去设置排序"
				}
			case "archive", "service":
				verb = "填写"
			case "recap=shared", "recap=claude", "recap=agy":
				verb = "安装回顾技能"
			case "week":
				verb = "返回原清单"
				if picker == nil {
					shortcut, verb = "week", "查看近 7 天"
				}
			case "ready":
				verb = "返回"
			case "pi=install", "agy=install":
				verb = "开启"
			case "test":
				verb = "发送测试"
			case "rank=manual", "rank=auto":
				if addr, _ := cfg.service(); addr == "" {
					verb = "填写地址"
				}
			case "suggest=gemma4":
				if c.current() {
					verb = "重新检查"
				} else {
					if preview == "" {
						code, state, next := ollamaStatus(true)
						preview = strings.TrimPrefix(strings.TrimPrefix(state, "首选 Ollama · "), "本机 Ollama · ") + "。"
						if code == "offline" {
							step, _, _ := strings.Cut(next, "\n启动后")
							preview += "\n" + step
						}
					}
					tip += "\n本机检查：Ollama · " + preview
				}
			}
			if strings.HasPrefix(c.action, "search=") {
				shortcut = c.action
				command, _, _ = strings.Cut(c.tip, "\n")
				verb = "按示例搜索   C 退出并显示命令"
			}
			keep = c.current() && verb == "保存"
			if keep {
				verb = "保持原样"
			}
			hint = "回车" + verb
			nav = "Esc 返回"
			if picker != nil {
				nav = "Esc 返回原清单"
			}
			if len(row.choices) > 1 {
				nav = "↑↓ 或数字选中   " + nav
			}
		}
		lines := []string{title}
		for _, msg := range []string{hint, note} {
			if msg == "" {
				continue
			}
			for _, part := range wrap(msg, s.w, 3) {
				line := s.cell()
				line.put("1;"+accent, part, s.w)
				lines = append(lines, line.String())
			}
		}
		info := wrap(tip, s.w, s.h)
		if nav != "" {
			footer := wrap(nav, s.w, 2)
			if len(lines)+len(labels)+len(info)+len(footer)+3 <= s.h {
				info = append(info, "")
			}
			info = append(info, footer...)
		}
		if len(lines)+len(info)+len(labels)+2 <= s.h {
			lines = append(lines, "")
		}
		start := len(lines)
		height := max(1, s.h-len(lines)-len(info)-1)
		first := max(0, selected-height+1)
		cursor := start + selected - first
		for i := first; i < min(len(labels), first+height); i++ {
			style, prefix := "", "  "
			if i == selected {
				style, prefix = "1;7;"+accent, "> "
			}
			line := s.cell()
			line.put(style, fmt.Sprintf("%s%d. ", prefix, i+1), s.w)
			var ids []string
			if choice < 0 {
				ids = []string{menu[i].id}
			} else if len(row.choices) > 0 {
				ids = row.choices[i].agents
			}
			for _, id := range ids {
				if mark := s.agentMark(id); mark != "" {
					col := line.at
					line.put(style, mark, s.w-col)
					line.icon(id, col)
				}
			}
			line.put(style, labels[i], s.w-line.at)
			lines = append(lines, line.String())
		}
		if len(lines)+len(info) < s.h {
			lines = append(lines, "")
		}
		lines = append(lines, info...)
		s.draw(lines, 0, cursor)
		select {
		case sig := <-s.resize:
			if sig != syscall.SIGWINCH {
				break loop
			}
			s.size()
		case e := <-s.events:
			if s.terminalReply(e) {
				continue
			}
			if keep && e.key == "enter" {
				e.key = "esc"
			}
			if recheck && (e.key == "text" && strings.EqualFold(e.text, "r") || e.key == "enter" && choice >= 0) {
				rows = cfg.setupRows(true)
				choice, note = -1, "已重新检查："+rows[at].state
				continue
			}
			if e.key == "ctrl-s" && shortcut == "week" {
				choice, note = 0, ""
				continue
			}
			if shortcut != "" && (e.key == "enter" || e.key == "text" && strings.EqualFold(e.text, "s")) {
				s.draw([]string{"正在查找本机会话…"}, 0, 0)
				var scope query
				x, scope, err = browseIndex(x, shortcut == "week")
				if err != nil {
					note, err = oneLine(err.Error()), nil
					continue
				}
				_, q, _ := strings.Cut(shortcut, "=")
				if shortcut == "week" {
					choice = -1
				}
				picker = s.picker(q)
				picker.guide = &scope
				continue
			}
			switch e.key {
			case "quit", "ctrl-c", "ctrl-d":
				break loop
			case "esc", "left", "backspace":
				if choice < 0 {
					if expanded {
						expanded, at, note = false, common, ""
						continue
					}
					break loop
				}
				choice, note = -1, ""
				if picker != nil {
					picker.done = false
				} else if len(row.choices) > 0 && shortcut == "" {
					note = row.name + "保持原样：" + row.state
				}
				continue
			case "click":
				if e.y >= start && e.y < start+height && e.y-start+first < len(labels) {
					selected = e.y - start + first
				}
			case "up", "wheel-up":
				selected = (selected + len(labels) - 1) % len(labels)
			case "down", "wheel-down":
				selected = (selected + 1) % len(labels)
			case "text":
				if command != "" && strings.EqualFold(e.text, "c") {
					example = command
					break loop
				}
				if strings.EqualFold(e.text, "q") {
					break loop
				}
				if len(e.text) == 1 && e.text[0] >= '1' && int(e.text[0]-'1') < len(labels) {
					selected = int(e.text[0] - '1')
				}
			case "right", "enter":
				if e.key == "right" && choice >= 0 {
					continue
				}
				if choice < 0 {
					if !expanded && at == common {
						expanded, at, note = true, 0, ""
						continue
					}
					choice, note, preview = 0, "", ""
					for i, c := range row.choices {
						if c.current() {
							choice = i
						}
					}
					continue
				}
				if len(row.choices) == 0 {
					choice = -1
					continue
				}
				c := row.choices[choice]
				if c.action == "ready" || c.action == "week" {
					choice, note = -1, askRecap
					if picker != nil {
						picker.done = false
					}
					continue
				}
				if c.action == "suggest=jev" && jevURL == "" {
					at, choice, note = 2, 0, "请先选联网排序，再回来设置联想。"
					continue
				}
				if s.h < start+len(info)+1 || s.w < 28 {
					note = "请放大终端，查看完整提示后再继续"
					continue
				}
				if c.action == "test" {
					s.draw([]string{"正在用示例测试 Jev 排序…"}, 0, 0)
					choice, note = -1, testJevRanking()
					continue
				}

				updated, err := s.saveChoice(cfg, c.action)
				if errors.Is(err, errSetupQuit) {
					break loop
				}
				if err != nil {
					note = strings.Map(func(r rune) rune {
						if unicode.IsControl(r) {
							return ' '
						}
						return r
					}, err.Error())
					continue
				}
				updated.apply()
				cfg, rows = updated, updated.setupRows(true)
				saved[row.name], choice = true, -1
				i := at
				if expanded {
					i += common
				}
				note = "已保存：" + row.name + " → " + rows[i].state
				if row.name == "回顾项目" {
					if picker != nil {
						choice = selected
						if c.action == "recap=shared" {
							choice = 1
						}
						note = "已安装。按 Q 退出并保留提问示例。"
					} else {
						note += "\n" + askRecap
					}
				}
				continue
			default:
				continue
			}
			note = ""
			if choice < 0 {
				at = selected
			} else {
				choice = selected
			}
		}
	}
	var result strings.Builder
	for _, row := range rows {
		if saved[row.name] {
			fmt.Fprintf(&result, "%s：%s\n", row.name, row.state)
			if row.name == "回顾项目" {
				fmt.Fprintln(&result, askRecap)
			} else if row.name == "输入联想" {
				if row.code == "offline" || row.code == "missing_model" {
					fmt.Fprintln(&result, "重新检查：运行 resume onboard，选 4 后按 R。")
				} else {
					next, _, _ := strings.Cut(row.tip, "\n")
					fmt.Fprintln(&result, next)
				}
			}
		}
	}
	if example != "" {
		fmt.Fprintf(&result, "在终端运行：\n%s\n", example)
	}
	return result.String(), picker, err
}

func testJevRanking() string {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	samples := []*session{{title: "修复登录白屏"}, {title: "调整按钮颜色"}}
	if err := rerank(ctx, "登录 白屏", samples); err != nil || samples[0].probability == nil && samples[1].probability == nil {
		return "测试失败：请检查网络、服务地址和密钥。搜索时仍可用本机排序。"
	}
	return "测试通过：Jev 已返回示例的排序结果。"
}

var errSetupQuit = errors.New("退出设置")

func (s *screen) saveChoice(cfg settings, action string) (settings, error) {
	if action == "archive" {
		dir, err := s.setupInput("归档目录（包含 MANIFEST.tsv）", false)
		if err != nil {
			return cfg, err
		}
		if dir == "" || dir == "off" {
			return cfg, errors.New("请填写归档目录")
		}
		return cfg.change("archive=" + dir)
	}
	addr, _ := cfg.service()
	if action != "service" && (addr != "" || action != "rank=manual" && action != "rank=auto") {
		return cfg.change(action)
	}
	if _, ok := os.LookupEnv("RESUME_JEV_URL"); ok {
		return cfg, errors.New("终端关闭了 Jev。先运行 unset RESUME_JEV_URL，再打开设置")
	}
	old := cfg
	if action != "service" {
		if action == "rank=auto" && os.Getenv("RESUME_JEV_DELAY") == "manual" {
			return cfg, errors.New("请先运行 unset RESUME_JEV_DELAY，再打开设置")
		}
		cfg.Rank = strings.TrimPrefix(action, "rank=")
	} else if cfg.URL == "" {
		cfg.Rank = "local"
	}
	mode := "仅修改连接信息"
	switch action {
	case "rank=manual":
		mode = "按 Ctrl-R 才联网排序"
	case "rank=auto":
		mode = "自动联网排序"
	}
	root, err := s.setupInput(mode+" · 1/2  Jev 服务地址\n请只填你信任的地址，例如 https://api.typesafe.ai。下一步填写可选密钥。", false)
	if err != nil {
		return cfg, err
	}
	cfg.URL = strings.TrimRight(root, "/")
	if cfg.URL == "" {
		return cfg, errors.New("请填写 Jev 服务地址")
	}
	if err := cfg.validate(); err != nil {
		return cfg, err
	}
	cfg.Key, err = s.setupInput(mode+" · 2/2  密钥（免密服务可留空）。回车将覆盖原密钥，明文保存在仅你可读的 ~/.config/resume/settings.json。", true)
	if err != nil {
		return cfg, err
	}
	return cfg, cfg.save(old)
}

func (s *screen) setupInput(prompt string, secret bool) (string, error) {
	var input []rune
	for {
		lines := wrap(prompt, s.w, s.h)
		if len(lines)+2 > s.h || s.w < 28 {
			return "", errors.New("请放大终端后再填写")
		}
		lines = append(lines, "回车确认   Esc 取消   Ctrl-U 清空")
		value := string(input)
		if secret {
			value = strings.Repeat("*", len(input))
		}
		lines = append(lines, "> "+fit(value, max(1, s.w-3)))
		s.draw(lines, min(s.w-1, 2+width(value)), len(lines)-1)
		select {
		case sig := <-s.resize:
			if sig != syscall.SIGWINCH {
				return "", errSetupQuit
			}
			s.size()
		case e := <-s.events:
			if s.terminalReply(e) {
				continue
			}
			switch e.key {
			case "quit", "ctrl-c", "ctrl-d":
				return "", errSetupQuit
			case "esc":
				return "", errors.New("已取消，原设置保留")
			case "ctrl-u":
				input = nil
			case "backspace":
				input = input[:max(0, len(input)-1)]
			case "enter":
				return strings.TrimSpace(string(input)), nil
			case "text":
				if len(input)+len(e.text) > 4096 || strings.ContainsFunc(e.text, unicode.IsControl) {
					return "", errors.New("请只输入一行，最多 4096 个字符")
				}
				input = append(input, []rune(e.text)...)
			}
		}
	}
}
