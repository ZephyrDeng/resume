package main

import (
	"embed"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
)

//go:embed assets/agents/*.png
var agentPNGs embed.FS

const kittyQuery = "\x1b_Gi=5471,a=q,t=d,f=24,s=1,v=1;AAAA\x1b\\"

func (s *screen) startIcons() {
	if s.ascii || s.mono || os.Getenv("TMUX") != "" || os.Getenv("STY") != "" {
		return
	}
	app := strings.ToLower(os.Getenv("TERM_PROGRAM"))
	switch {
	case app == "iterm.app", app == "wezterm", os.Getenv("WEZTERM_EXECUTABLE") != "":
		s.icons = agentIcons(nil)
	case app == "rex", app == "ghostty", os.Getenv("KITTY_WINDOW_ID") != "", os.Getenv("TERM") == "xterm-kitty":
		// 等终端肯定答复后再发 PNG，不阻塞首屏。
		s.queryIcons = true
		os.Stdout.WriteString(kittyQuery)
	}
}

// 终端的回复可能在切换页面之后才到，整个屏幕共用一次检测结果。
func (s *screen) terminalReply(e event) bool {
	switch e.key {
	case "background":
		s.light = isLight(e.text)
	case "kitty":
		if s.queryIcons {
			s.queryIcons, s.kitty = false, true
			var upload strings.Builder
			s.icons = agentIcons(&upload)
			os.Stdout.WriteString(upload.String())
		}
	default:
		return false
	}
	return true
}

// Kitty 只上传一次，重画时按 ID 放置。iTerm2 的图片跟随单元格。
func agentIcons(kitty *strings.Builder) map[string]string {
	icons := map[string]string{}
	for i, a := range agents {
		png, err := agentPNGs.ReadFile("assets/agents/" + a.name + ".png")
		if err != nil {
			continue
		}
		data := base64.StdEncoding.EncodeToString(png)
		if kitty == nil {
			icons[a.name] = "\x1b]1337;File=inline=1;width=2;height=1:" + data + "\a"
			continue
		}
		id := os.Getpid()*32 + i + 1
		fmt.Fprintf(kitty, "\x1b_Ga=t,f=100,i=%d,q=2,", id)
		for len(data) > 4096 {
			kitty.WriteString("m=1;" + data[:4096] + "\x1b\\\x1b_Gq=2,")
			data = data[4096:]
		}
		kitty.WriteString("m=0;" + data + "\x1b\\")
		icons[a.name] = fmt.Sprintf("\x1b_Ga=p,i=%d,c=2,r=1,C=1,q=2\x1b\\", id)
	}
	return icons
}

// badge 已预留两格图片和一格间距。只有内嵌图标能绕过正文的控制字符过滤。
func (r *cells) icon(name string, col int) {
	if icon := r.theme.icons[name]; icon != "" && col >= 0 && r.at >= col+3 {
		fmt.Fprintf(r, "\x1b[%dG%s\x1b[%dG", r.off+col+1, icon, r.off+r.at+1)
	}
}

// 会话列表和工作树预览给 agent 留了 11 列。
func (r *cells) agentColumn(name string) {
	col := r.at
	r.put(r.theme.agentStyle(name), strings.Replace(r.theme.badge(name), "copilot-vscode", "vscode", 1), 11)
	r.icon(name, col)
}
