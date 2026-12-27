package main

import (
	"fmt"
	"os"
	"strings"
)

// See docs/identity.md for text fallbacks, icon sources and colors.
type badge struct {
	glyph, plain string
	light        int
}

var badges = map[string]badge{
	"claude": {light: 130}, "codex": {">_", ">_", 235}, "pi": {"\u286f\u28a3", "", 24}, "agy": {light: 25},
	"cursor": {light: 235}, "grok": {light: 235}, "copilot": {light: 54}, "copilot-vscode": {light: 54},
	"opencode": {light: 239}, "crush": {light: 55}, "kimi": {light: 25}, "hermes": {light: 94}, "vibe": {light: 130}, "fx": {light: 235},
}

type theme struct {
	light, mono, ascii bool
	icons              map[string]string
}

func terminalTheme() theme {
	term := os.Getenv("TERM")
	_, plain := os.LookupEnv("NO_COLOR")
	low := !strings.Contains(term, "256") && os.Getenv("COLORTERM") == "" && !strings.Contains(term, "direct")
	return theme{mono: plain || low, ascii: os.Getenv("RESUME_ASCII") == "1" || term == "dumb" || os.Getenv("LANG") == "C"}
}
func (t theme) badge(name string) string { return t.agentMark(name) + name }

func (t theme) agentMark(name string) string {
	if t.icons[name] != "" {
		return "   "
	}
	b := badges[name]
	mark := b.glyph
	if t.ascii {
		mark = b.plain
	}
	if mark == "" {
		return ""
	}
	return mark + " "
}

func (t theme) agentStyle(name string) string {
	if a := agentOf(name); a != nil {
		color := int(a.color)
		if t.light {
			color = badges[name].light
		}
		return fmt.Sprintf("38;5;%d", color)
	}
	return dim
}

const (
	fuzzyStyle    = "4;38;5;81"
	semanticStyle = "3;38;5;176"
)

func (t theme) style(style string) string {
	if t.mono {
		if style == hot {
			return "1;4"
		}
		plain, _, _ := strings.Cut(style, "38;5;")
		return strings.TrimSuffix(plain, ";")
	}
	if t.light {
		switch style {
		case hot:
			return "1;4;38;5;130"
		case semanticStyle:
			return "3;38;5;90"
		case fuzzyStyle:
			return "4;38;5;25"
		case green:
			return "38;5;22"
		case red:
			return "38;5;124"
		case dim:
			return "38;5;240"
		case "1;" + accent:
			return "1;38;5;25"
		case "1;7;" + accent:
			return "1;7;38;5;25"
		case accent:
			return "38;5;25"
		}
	}
	return style
}
func (s *screen) cell() *cells { return &cells{theme: s.theme} }
