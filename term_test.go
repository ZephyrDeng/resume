package main

import (
	"encoding/base64"
	"image/png"
	"strings"
	"testing"
)

func Test按键(t *testing.T) {
	for in, want := range map[string]string{
		"a":                              "text(a)",
		"ab":                             "text(a) text(b)",
		"恢复":                             "text(恢复)",
		"\r\t\x7f\x12":                   "enter tab backspace ctrl-r",
		"\x1b[A\x1bOB\x1b[Z":             "up down shift-tab",
		"\x1b[1;2A\x1b[1;3D\x1b[5~":      "shift-up alt-left page-up",
		"\x1bb\x1b\x7f":                  "alt-b alt-backspace",
		"\x1b\x1b[A":                     "esc up",
		"\x1b[200~a\r\nb\x1b[201~c":      "text(a\r\nb) text(c)", // 粘贴里的换行不能当回车
		"\x1b[<0;5;3M\x1b[<0;5;3m":       "click@4,2",
		"\x1b[<65;1;1M":                  "wheel-down@0,0",
		"\x1b]11;rgb:ffff/ffff/ff\ax":    "background(rgb:ffff/ffff/ff) text(x)",
		"\x1b]11;rgb:0/0/0\x1b\\x":       "background(rgb:0/0/0) text(x)",
		"\x1b[99~\x1b[?1u\x1bP1+r\x1b\\": "",
	} {
		var got []string
		b := []byte(in)
		for len(b) > 0 {
			e, n := parseKey(b)
			if n == 0 {
				got = append(got, "不完整")
				break
			}
			if b = b[n:]; e.key == "" {
				continue
			}
			s := e.key
			if e.text != "" {
				s += "(" + e.text + ")"
			}
			if e.key == "click" || strings.HasPrefix(e.key, "wheel") {
				s += "@" + string(rune('0'+e.x)) + "," + string(rune('0'+e.y))
			}
			got = append(got, s)
		}
		if s := strings.Join(got, " "); s != want {
			t.Errorf("%q 认成 %q，应为 %q", in, s, want)
		}
	}
	for _, in := range []string{"\x1b", "\x1b[", "\x1b[1;2", "\x1b[200~粘贴到一半", "\x1b]11;rgb:", "\xe6\x81"} {
		if _, n := parseKey([]byte(in)); n != 0 {
			t.Errorf("%q 还不完整，却读走了 %d 个字节", in, n)
		}
	}
	if !isLight("rgb:ffff/ffff/f0f0") || isLight("rgb:1c1c/1c1c/1c1c") || isLight("乱写") {
		t.Error("背景深浅判断不对")
	}
}

func Test排版(t *testing.T) {
	r := &cells{}
	r.put("", "危险\x1b]52;c;x\a标题\n很长很长", 12) // 会话里的控制字符不能传给终端
	if s := r.String(); strings.ContainsAny(strings.TrimPrefix(s, "\x1b[0m"), "\x1b\a\n") || r.at > 12 {
		t.Errorf("%q %d", s, r.at)
	}
	for _, l := range wrap("中文abc很长的一段 text without end", 7, 99) {
		if width(l) > 7 {
			t.Errorf("%q 太宽", l)
		}
	}
	if got := strings.Join(wrap("一二三四五", 4, 2), "|"); got != "一二|三四" {
		t.Error(got)
	}
}

func TestAgentPNGs(t *testing.T) {
	var upload strings.Builder
	kitty, iterm := agentIcons(&upload), agentIcons(nil)
	parts := strings.Split(upload.String(), "\x1b_Ga=t,")
	if len(parts) != len(agents)+1 {
		t.Fatal("missing Kitty uploads")
	}
	for i, a := range agents {
		var data strings.Builder
		for chunk := range strings.SplitSeq(parts[i+1], "\x1b\\") {
			if chunk == "" {
				continue
			}
			_, part, ok := strings.Cut(chunk, ";")
			if !ok || len(part) > 4096 {
				t.Fatal("invalid Kitty chunk", a.name)
			}
			data.WriteString(part)
		}
		if kitty[a.name] == "" || !strings.HasSuffix(iterm[a.name], ":"+data.String()+"\a") {
			t.Fatal("mismatched icon", a.name)
		}
		if _, err := png.Decode(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data.String()))); err != nil {
			t.Fatal(a.name, err)
		}
	}
}

func TestNarrowIconFilters(t *testing.T) {
	u := ui{screen: &screen{theme: theme{icons: agentIcons(nil)}}, counts: map[string]int{"claude": 88, "codex": 99}}
	line := u.chips(27)
	if len(u.targets) != 3 || u.targets[2].x1 != 27 || strings.Count(line, "File=inline=1") != 2 {
		t.Fatal("filters should keep both icons and click targets without counts")
	}
}
