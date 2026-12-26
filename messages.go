package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

type message struct {
	Role      string `json:"role"`
	Time      string `json:"time,omitempty"`
	Text      string `json:"text"`
	File      string `json:"file"`
	Line      int    `json:"line"`
	Truncated bool   `json:"truncated,omitempty"`
}

// 工具输出只在显式请求时从源文件读取，不写入搜索索引。
func toolResult(agent string, d *record) string {
	switch agent {
	case "codex":
		if d.Type == "response_item" && (d.Payload.Type == "function_call_output" || d.Payload.Type == "custom_tool_call_output") {
			return textOf(d.Payload.Output)
		}
	case "pi":
		if d.Type == "message" && d.Message.Role == "toolResult" {
			return textOf(d.Message.Content)
		}
	case "claude":
		if d.Type == "user" && !d.IsMeta && !d.IsSidechain {
			var parts []struct {
				Type    string
				Content json.RawMessage
			}
			decode(d.Message.Content, &parts)
			var texts []string
			for _, p := range parts {
				if p.Type == "tool_result" {
					texts = append(texts, textOf(p.Content))
				}
			}
			return strings.Join(texts, "\n")
		}
	}
	return ""
}

func (o jsonOptions) inspect(x *index, words []string) error {
	s, err := x.byID(words[0])
	if err != nil {
		return err
	}
	if s.agent != "pi" && s.agent != "claude" && s.agent != "codex" {
		return fmt.Errorf("%s 不支持结构化消息", s.agent)
	}
	needle := lower(strings.Join(words[1:], " "))
	rows := []message{}
	line, after := 0, -1
	emit := func(role, body, at string) {
		if after == 0 || body == "" || o.role != "" && role != o.role {
			return
		}
		start := 0
		if after > 0 {
			after--
		} else if needle != "" {
			if pos := indexFold(bytesOf(body), needle); pos >= 0 {
				after = o.window
				start = step(body, pos, -500)
			} else if o.window == 0 {
				return
			}
		}
		part := cut(body[start:], 2000)
		rows = append(rows, message{role, at, strings.Clone(part), s.file, line, len(part) != len(body)})
		if needle == "" {
			rows = last(rows, 50)
		} else if after < 0 {
			rows = last(rows, o.window)
		}
	}
	state := parsed{subagent: s.subagent}
	err = readUntil(s.file, func(b []byte) bool {
		line++
		var d record
		if !decode(b, &d) {
			return false
		}
		role, content, at := readers[s.agent].read(&d, &state)
		if s.agent == "claude" {
			if d.SessionID != state.id || !s.subagent && state.id != s.id {
				return false
			}
			if s.subagent {
				d.IsSidechain = false
			}
		} else if state.id != s.id {
			return false
		}
		if role == "user" || role == "assistant" {
			emit(role, clean(textOf(content)), at)
		}
		if o.tools {
			emit("tool", toolResult(s.agent, &d), d.Timestamp)
		}
		return after == 0
	})
	if err != nil {
		return err
	}
	if needle != "" && after < 0 {
		rows = []message{}
	}
	return json.NewEncoder(os.Stdout).Encode(rows)
}
