package main

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// 一次搜索：关键词，加上写在里面的筛选条件
//
//	agent:claude,codex   -agent:pi   agent:!pi     名字可以只写开头
//	dir:backend,!test                              目录里含这段文字，不分大小写
//	date:today  yesterday  week  month  <2d  >1w   单位 m h d w mo y
type query struct {
	toolTerms []string
	text      string // 去掉筛选条件后的关键词
	rules     []func(s *segment, i int) bool
	project   func(cwd string) bool // 同一档里先列这个项目的会话；nil 是不分
}

func parseQuery(q string, now time.Time) query {
	var words []string
	out := query{}
	toolOnly := false
	for _, w := range strings.Fields(q) {
		key, list, ok := strings.Cut(w, ":")
		key, not := strings.CutPrefix(strings.ToLower(key), "-")
		var match func(v string) func(*segment, int) bool // 不认识的值返回 nil，整个词就当普通关键词
		switch {
		case !ok:
		case key == "agent":
			match = byAgent
		case key == "branch":
			match = func(v string) func(*segment, int) bool {
				v = strings.ToLower(v)
				return func(s *segment, i int) bool { return strings.Contains(strings.ToLower(text(s.field(i, fBranch))), v) }
			}
		case key == "tool":
			match = byTool
		case key == "type" && list == "tool":
			toolOnly = !not
			match = func(string) func(*segment, int) bool { return byTool("") }
		case key == "dir":
			match = byDir
		case key == "date":
			match = func(v string) func(*segment, int) bool { return byDate(v, now) }
		}
		var any, none []func(*segment, int) bool
		for v := range strings.SplitSeq(list, ",") {
			if v == "" { // 还没写完
				continue
			}
			v, inverted := strings.CutPrefix(v, "!")
			if match == nil || match(v) == nil {
				words, any, none = append(words, w), nil, nil
				break
			}
			if inverted != not {
				none = append(none, match(v))
			} else {
				if key == "tool" {
					out.toolTerms = append(out.toolTerms, v)
				}
				any = append(any, match(v))
			}
		}
		if match == nil && list == "" {
			words = append(words, w)
		}
		hit := func(s *segment, i int) func(func(*segment, int) bool) bool {
			return func(f func(*segment, int) bool) bool { return f(s, i) }
		}
		if len(any) > 0 {
			out.rules = append(out.rules, func(s *segment, i int) bool { return slices.ContainsFunc(any, hit(s, i)) })
		}
		if len(none) > 0 {
			out.rules = append(out.rules, func(s *segment, i int) bool { return !slices.ContainsFunc(none, hit(s, i)) })
		}
	}
	if toolOnly {
		for _, v := range words {
			out.rules = append(out.rules, byTool(v))
		}
		out.toolTerms = append(out.toolTerms, words...)
		if len(out.toolTerms) == 0 {
			out.toolTerms = []string{""}
		}
	} else {
		out.text = strings.Join(words, " ")
	}
	return out
}

func byAgent(v string) func(*segment, int) bool {
	v = strings.ToLower(v)
	if !slices.ContainsFunc(agents, func(a *agent) bool { return strings.HasPrefix(a.name, v) }) {
		return nil
	}
	exact := agentOf(v) != nil // agent:copilot 不包括 copilot-vscode
	return func(s *segment, i int) bool {
		name := text(s.field(i, fAgent))
		return name == v || !exact && strings.HasPrefix(name, v)
	}
}

func byDir(v string) func(*segment, int) bool {
	v = strings.ToLower(v)
	return func(s *segment, i int) bool { return strings.Contains(strings.ToLower(text(s.field(i, fCwd))), v) }
}

func byDate(v string, now time.Time) func(*segment, int) bool {
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	from, to := time.Time{}, now.AddDate(100, 0, 0)
	switch strings.ToLower(v) {
	case "today":
		from = day
	case "yesterday":
		from, to = day.AddDate(0, 0, -1), day
	case "week":
		from = now.AddDate(0, 0, -7)
	case "month":
		from = now.AddDate(0, 0, -30)
	default:
		if len(v) < 3 || v[0] != '<' && v[0] != '>' {
			return nil
		}
		digits := len(v[1:]) - len(strings.TrimLeft(v[1:], "0123456789"))
		n, err := strconv.Atoi(v[1 : 1+digits])
		if err != nil || n > 100000 {
			return nil
		}
		var at time.Time
		switch strings.ToLower(v[1+digits:]) {
		case "m":
			at = now.Add(-time.Duration(n) * time.Minute)
		case "h":
			at = now.Add(-time.Duration(n) * time.Hour)
		case "d":
			at = now.AddDate(0, 0, -n)
		case "w":
			at = now.AddDate(0, 0, -7*n)
		case "mo":
			at = now.AddDate(0, 0, -30*n)
		case "y":
			at = now.AddDate(0, 0, -365*n)
		default:
			return nil
		}
		if v[0] == '<' {
			from = at
		} else {
			to = at
		}
	}
	a, b := from.UnixMilli(), to.UnixMilli()
	return func(s *segment, i int) bool { t := s.time(i); return t >= a && t < b }
}
