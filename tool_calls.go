package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"unicode"
)

const maxToolBytes = 32 << 10

var toolName = lazyPattern(`^[[:alnum:]_./:-]{1,128}$`)
var dangerousArg = lazyPattern(`(?i)token|password|passwd|access.key|api.key|secret|credential|cookie|auth|bearer|password|密码|密钥|private.key|://[^ /]+@|[A-Za-z_][A-Za-z_0-9]*=|--?(?:p|u|H)\s|data:image|base64`)

// Deliberately narrow. Never ingest bodies, environment, stdin, diffs or results.
func (p *parsed) call(name string, raw json.RawMessage) {
	if p.calls.Len() >= maxToolBytes || !toolName().MatchString(name) || secret.MatchString(name) {
		return
	}
	var params map[string]any
	if len(raw) > 0 && len(raw) < 64<<10 {
		if raw[0] == '"' {
			var str string
			if json.Unmarshal(raw, &str) == nil {
				raw = []byte(str)
			}
		}
		json.Unmarshal(raw, &params)
	}
	words := []string{name}
	for _, key := range slices.Sorted(maps.Keys(params)) {
		switch strings.ToLower(key) {
		case "cmd", "command", "path", "file_path", "filepath", "workdir", "cwd", "directory", "pattern", "glob", "args", "limit", "offset", "line", "timeout", "timeout_ms":
		default:
			continue
		}
		value := params[key]
		if list, ok := value.([]any); ok {
			var args []string
			for _, arg := range list {
				text, ok := arg.(string)
				if !ok {
					args = nil
					break
				}
				args = append(args, text)
			}
			if len(args) == 0 {
				continue
			}
			value = strings.Join(args, " ")
		}
		v, _ := json.Marshal(value)
		if len(v) > 1024 || dangerousArg().Match(v) || len(v) == 0 || v[0] == '{' {
			continue
		}
		var text string
		if json.Unmarshal(v, &text) != nil {
			text = string(v)
		}
		if dangerousArg().MatchString(text) || strings.ContainsFunc(text, unicode.IsControl) {
			continue
		}
		words = append(words, key+"="+redact(text, 0, len(text)))
	}
	line := strings.Join(words, " ")
	if len(line) <= 2048 && p.calls.Len()+len(line) < maxToolBytes {
		p.calls.WriteString(line + "\n")
	}
}

type toolPart struct {
	Type, Name, Tool, ToolName string
	Args                       json.RawMessage
	Arguments, Input           json.RawMessage
	Function                   *struct {
		Name      string
		Arguments json.RawMessage
	}
	State struct{ Input json.RawMessage }
}

func (p *parsed) parts(raw []byte, kind string) {
	if kind == "claude" && !bytes.Contains(raw, []byte("tool_use")) || kind == "pi" && !bytes.Contains(raw, []byte("toolCall")) {
		return
	}
	if len(raw) > 512<<10 || len(raw) == 0 || raw[0] != '[' {
		return
	}
	var parts []toolPart
	if json.Unmarshal(raw, &parts) != nil {
		return
	}
	for _, part := range parts {
		switch kind {
		case "cursor":
			if part.Type == "tool-call" {
				p.call(part.ToolName, part.Args)
			}
		case "claude":
			if part.Type == "tool_use" {
				p.call(part.Name, part.Input)
			}
		case "pi":
			if part.Type == "toolCall" {
				p.call(part.Name, part.Arguments)
			}
		case "openai":
			if part.Function != nil && (part.Type == "function" || part.Type == "") {
				p.call(part.Function.Name, part.Function.Arguments)
			}
		}
	}
}
func byTool(v string) func(*segment, int) bool {
	v = lower(v)
	return func(s *segment, i int) bool {
		b := s.bodyOf(i, bTools)
		return len(b) > 0 && (v == "" || containsFold(b, v))
	}
}
func toolHit(s *session, terms []string) string {
	if len(terms) == 0 {
		return ""
	}
	for l := range strings.Lines(s.calls) {
		for _, term := range terms {
			i := indexFold(bytesOf(l), lower(term))
			if i >= 0 {
				return "tool call · " + oneLine(l[step(l, i, -50):step(l, i, 110)])
			}
		}
	}
	return ""
}
