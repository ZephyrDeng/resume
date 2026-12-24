package main

import (
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
)

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// 前 n 个字
func cut(s string, n int) string { return s[:step(s, 0, n)] }

// 从字节位置 i 起走 n 个字（负数往回），停在边界内
func step(s string, i, n int) int {
	for ; n > 0 && i < len(s); n-- {
		for i++; i < len(s) && s[i]&0xc0 == 0x80; i++ {
		}
	}
	for ; n < 0 && i > 0; n++ {
		for i--; i > 0 && s[i]&0xc0 == 0x80; i-- {
		}
	}
	return i
}

// 只转 ASCII，保证字节位置和原文对得上
func lower(s string) string {
	b := []byte(s)
	lowerBytes(b)
	return string(b)
}

func lowerBytes(b []byte) {
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 32
		}
	}
}

// 补齐或截短到 n 列，截短时留结尾
func fit(s string, n int) string {
	w := 0
	for _, c := range s {
		w += charWidth(c)
	}
	if w > n {
		for i, c := range s {
			if w <= n-1 {
				s = "…" + s[i:]
				w++
				break
			}
			w -= charWidth(c)
		}
	}
	return s + strings.Repeat(" ", max(0, n-w))
}

// 今年的写月日时分，更早的写年月日
func when(ms int64) string {
	t := time.UnixMilli(ms)
	if t.Year() == time.Now().Year() {
		return t.Format("01-02 15:04")
	}
	return t.Format("2006-01-02 ")
}

var (
	treePath  = regexp.MustCompile(`^(.*/(?:orca/workspaces/[^/]+|\.rex-worktrees/[^/]+/[^/]+|\.claude/worktrees|\.worktrees)/[^/]+)`)
	treeRoots = regexp.MustCompile(`^.*/(orca/workspaces|\.rex-worktrees)/`)
)

func place(cwd string) string {
	if p := treeRoots.ReplaceAllString(cwd, ""); p != cwd || cwd == "" {
		return p
	}
	return path.Base(cwd)
}

var stateLabel = map[string]string{"running": "在跑", "archived": "归档", "dir_deleted": "目录已删"}

func state(s *session, live map[string]running) string {
	if _, ok := live[s.id]; ok {
		return "running"
	}
	if s.archived() {
		return "archived"
	}
	if !exists(s.cwd) {
		return "dir_deleted"
	}
	return "ready"
}

// 重定向输出里的一行
func line(s *session, live map[string]running) string {
	kind := s.agent
	if s.agent == "shell" {
		kind = "工作树"
	}
	return fmt.Sprintf("%s %s %s %s %s", when(s.t), fit(kind, 8), fit(stateLabel[state(s, live)], 8), fit(place(s.cwd), 30), s.title)
}

// 每个词在正文里第一次出现的前后文
func excerpts(s *session, q string, limit int) (out []string) {
	if s.toolMatch != "" && limit > 0 {
		out = append(out, s.toolMatch)
	}
	seen := map[string]bool{}
	for _, side := range [][2]string{{"你", s.prompts}, {s.agent, s.replies}} {
		for _, t := range strings.Fields(lower(q)) {
			i := indexFold(bytesOf(side[1]), t)
			if i < 0 || len(out) == limit {
				continue
			}
			e := side[0] + "：…" + oneLine(side[1][step(side[1], i, -50):step(side[1], i, 110)]) + "…"
			if !seen[e] {
				seen[e] = true
				out = append(out, e)
			}
		}
	}
	return
}

// 恢复时会发生什么，和普通情况不一样时才说
func status(x *index, s *session, live map[string]running) (string, error) {
	if r, ok := live[s.id]; ok {
		return "正在 " + first(r.app, r.tty) + " 里跑，回车切过去", nil
	}
	var out []string
	if s.archived() {
		out = append(out, "已归档，恢复时先拷回本机")
	}
	if !exists(s.cwd) {
		sp, err := locate(x, s)
		if err != nil {
			return "", err
		}
		if sp.tree != "" {
			out = append(out, fmt.Sprintf("目录已删，恢复时从 %s 的 %s 重建工作树", sp.repo, sp.ref))
		} else {
			out = append(out, "目录已删，恢复时改在 "+sp.dir+" 打开")
		}
	}
	return strings.Join(out, "；"), nil
}

func show(x *index, id, q string, live map[string]running) (string, error) {
	s, err := x.byID(id)
	if err != nil {
		return "", err
	}
	parsed := parseQuery(q, time.Now())
	q = parsed.text
	s.toolMatch = toolHit(s, parsed.toolTerms)
	out := []string{s.title, "", s.agent + "  " + s.id, "目录  " + s.cwd, "分支  " + first(s.branch, "未记录")}
	note, err := status(x, s, live)
	if err != nil {
		return "", err
	}
	if note != "" {
		out = append(out, "状态  "+note)
	}
	if found := excerpts(s, q, 6); len(found) > 0 {
		out = append(append(out, "", "— 命中 —"), found...)
	}
	if s.prompts != "" {
		out = append(out, "", "— 最近输入 —")
		for _, p := range last(strings.Split(s.prompts, "\n\n"), 4) {
			out = append(out, "› "+cut(oneLine(p), 200))
		}
		reply := strings.Join(last(strings.Split(s.replies, "\n\n"), 6), "\n")
		out = append(out, "", "— 最后回复 —", reply[step(reply, len(reply), -900):])
	}
	return strings.Join(out, "\n"), nil
}

func last[T any](list []T, n int) []T { return list[max(0, len(list)-n):] }
