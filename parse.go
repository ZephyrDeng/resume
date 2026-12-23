package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

// 解析：只留真人输入和 agent 正文，丢掉注入的技能清单、系统提醒、工具输出

type parsed struct {
	id, cwd, branch, title, named string
	hidden, yolo                  bool
	t                             int64 // 最后一条消息的毫秒时间戳
	prompts, replies              []string
}

// 四家记录的字段并在一起，各取所需；字段名大小写不敏感
type record struct {
	Type, Timestamp, Cwd string
	Message              struct {
		Role    string
		Content json.RawMessage
	}
	// claude
	SessionID, AiTitle, CustomTitle, PermissionMode, GitBranch, Entrypoint string
	IsSidechain, IsMeta, IsCompactSummary                                  bool
	Origin                                                                 *struct{ Kind string }
	// pi
	ID, Name string
	// codex
	Payload struct {
		ID, Cwd, Type, Role string
		Source, Content     json.RawMessage
		Git                 struct{ Branch string }
	}
	// agy
	Content   json.RawMessage
	CreatedAt string `json:"created_at"`
}

// 每家：先按字节筛出值得解析的行，再从记录里取出角色、正文、时间
var readers = map[string]struct {
	wanted []string
	read   func(*record, *parsed) (role string, content json.RawMessage, at string)
}{
	"claude": {[]string{`"type":"user"`, `"type":"assistant"`, `-title"`, `"permission-mode"`}, func(d *record, s *parsed) (string, json.RawMessage, string) {
		switch d.Type {
		case "ai-title":
			s.title = d.AiTitle
		case "custom-title":
			s.named = d.CustomTitle
		case "permission-mode":
			s.yolo = d.PermissionMode == "bypassPermissions"
		}
		if (d.Type != "user" && d.Type != "assistant") || d.IsSidechain {
			return "", nil, ""
		}
		if s.id == "" {
			s.id = d.SessionID
		}
		if s.cwd == "" {
			s.cwd = d.Cwd
		}
		if d.Cwd == s.cwd && d.GitBranch != "" {
			s.branch = d.GitBranch
		}
		if strings.HasPrefix(d.Entrypoint, "sdk") {
			s.hidden = true
		}
		if d.IsMeta || (d.Origin != nil && d.Origin.Kind != "human") {
			return "", nil, ""
		}
		if d.IsCompactSummary {
			return "assistant", d.Message.Content, d.Timestamp
		}
		return d.Type, d.Message.Content, d.Timestamp
	}},
	"pi": {[]string{`"type":"session`, `"role":"user"`, `"role":"assistant"`}, func(d *record, s *parsed) (string, json.RawMessage, string) {
		switch d.Type {
		case "session":
			s.id, s.cwd = d.ID, d.Cwd
		case "session_info":
			s.named = d.Name
			s.hidden = s.hidden || strings.HasPrefix(s.named, "subagent-")
		case "message":
			return d.Message.Role, d.Message.Content, d.Timestamp
		}
		return "", nil, ""
	}},
	"codex": {[]string{`"session_meta"`, `"type":"message"`}, func(d *record, s *parsed) (string, json.RawMessage, string) {
		p := &d.Payload
		if d.Type == "session_meta" && s.id == "" {
			s.id, s.cwd, s.branch = p.ID, p.Cwd, p.Git.Branch
			src := string(p.Source)
			s.hidden = strings.HasPrefix(src, "{") || src == `"exec"` || src == `"mcp"`
		}
		if d.Type == "response_item" && p.Type == "message" {
			return p.Role, p.Content, d.Timestamp
		}
		return "", nil, ""
	}},
	"agy": {[]string{`"USER_INPUT"`, `"PLANNER_RESPONSE"`}, func(d *record, s *parsed) (string, json.RawMessage, string) {
		switch d.Type {
		case "USER_INPUT":
			return "user", d.Content, d.CreatedAt
		case "PLANNER_RESPONSE":
			return "assistant", d.Content, d.CreatedAt
		}
		return "", nil, ""
	}},
}

func parse(agent, file string) (*parsed, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var in io.Reader = f
	if strings.HasSuffix(file, ".zst") {
		z, err := zstd.NewReader(f, zstd.WithDecoderConcurrency(1))
		if err != nil {
			return nil, err
		}
		defer z.Close()
		in = z
	}
	rd, s := readers[agent], &parsed{}
	for lines := bufio.NewReaderSize(in, 1<<16); ; {
		line, err := lines.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return nil, err
		}
		for _, w := range rd.wanted {
			if bytes.Contains(line, []byte(w)) {
				s.add(line, rd.read)
				break
			}
		}
		if err == io.EOF {
			return s, nil
		}
	}
}

func (s *parsed) add(line []byte, read func(*record, *parsed) (string, json.RawMessage, string)) {
	var d record
	if !decode(line, &d) { // 正在写入的最后一行可能不完整
		return
	}
	role, content, at := read(&d, s)
	if role != "user" && role != "assistant" {
		return
	}
	text := clean(textOf(content))
	if text == "" {
		return
	}
	if role == "user" {
		s.prompts = append(s.prompts, text)
	} else {
		s.replies = append(s.replies, text)
	}
	if ts, err := time.Parse(time.RFC3339, at); err == nil {
		s.t = max(s.t, ts.UnixMilli())
	}
}

// 个别字段类型对不上时，其余字段照常可用
func decode(b []byte, v any) bool {
	err := json.Unmarshal(b, v)
	var mismatch *json.UnmarshalTypeError
	return err == nil || errors.As(err, &mismatch)
}

func textOf(content json.RawMessage) string {
	if len(content) > 0 && content[0] == '"' {
		var t string
		decode(content, &t)
		return t
	}
	var parts []struct{ Type, Text string }
	decode(content, &parts)
	var out []string
	for _, p := range parts {
		if p.Type == "text" || p.Type == "input_text" || p.Type == "output_text" {
			out = append(out, p.Text)
		}
	}
	return strings.Join(out, "\n")
}

var (
	injected = regexp.MustCompile(`<(system-reminder|environment_context|user_instructions|INSTRUCTIONS|skill|command-message|local-command-\w+|task-notification|ADDITIONAL_METADATA|USER_SETTINGS_CHANGE|recommended_plugins|codex_internal_context|turn_aborted|subagent_notification|quoted_room_history)\b`)
	// Orca 时代自动塞进消息开头的说明与数据块，真人的话跟在后面
	orca      = regexp.MustCompile(`(?m)^\[(?:Orca:|Agent mail|Your [A-Z]+\.md|The skills from your)[\s\S]*?\]$`)
	orcaBlock = regexp.MustCompile(`(?m)^<<<$[\s\S]*?^>>>$`)
	agentsMD  = regexp.MustCompile(`(?m)^# AGENTS\.md instructions.*$`)
	wrappers  = strings.NewReplacer("<command-name>", " ", "</command-name>", " ", "<command-args>", " ", "</command-args>", " ", "<USER_REQUEST>", " ", "</USER_REQUEST>", " ")
)

func clean(t string) string {
	t = dropInjected(t)
	if orca.MatchString(t) {
		t = orca.ReplaceAllString(orcaBlock.ReplaceAllString(t, ""), "")
	}
	return strings.TrimSpace(wrappers.Replace(agentsMD.ReplaceAllString(t, "")))
}

// 删掉 <标签>…</标签> 整块；Go 正则不支持反向引用，所以自己找收尾标签
func dropInjected(t string) string {
	var out strings.Builder
	keep, pos := 0, 0
	for {
		m := injected.FindStringSubmatchIndex(t[pos:])
		if m == nil {
			break
		}
		start, closing := pos+m[0], "</"+t[pos+m[2]:pos+m[3]]+">"
		pos += m[1]
		if end := strings.Index(t[pos:], closing); end >= 0 {
			out.WriteString(t[keep:start])
			pos += end + len(closing)
			keep = pos
		}
	}
	if keep == 0 {
		return t
	}
	return out.String() + t[keep:]
}

// 分词与分段：中文切成相邻两字，英文数字交给 FTS5 自带分词

func isCJK(c rune) bool { return c >= 0x3400 && c <= 0x9fff }

func tokenize(t string) string {
	var out strings.Builder
	out.Grow(len(t) * 2)
	var prev rune
	run := 0
	end := func() {
		if run == 1 {
			out.WriteRune(prev)
		}
		if run > 0 {
			out.WriteByte(' ')
		}
		run = 0
	}
	for _, c := range t {
		if !isCJK(c) {
			end()
			out.WriteRune(c)
			continue
		}
		if run != 1 {
			out.WriteByte(' ')
		}
		if run > 0 {
			out.WriteRune(prev)
			out.WriteRune(c)
		}
		prev = c
		run++
	}
	end()
	return out.String()
}

const maxChunks = 9999

type chunk struct {
	mine bool
	text string
}

// 相邻的短消息并成一段，长消息按 600 字切开
func chunks(s *parsed) []chunk {
	var out []chunk
	for _, part := range []struct {
		mine bool
		msgs []string
	}{{true, s.prompts}, {false, s.replies}} {
		var buf []rune
		for _, m := range part.msgs {
			msg := []rune(m)
			if len(buf) > 0 && len(buf)+len(msg) > 600 {
				out = append(out, chunk{part.mine, string(buf)})
				buf = nil
			}
			buf = append(append(buf, msg...), '\n')
			for len(buf) > 900 {
				out = append(out, chunk{part.mine, string(buf[:600])})
				buf = buf[600:]
			}
		}
		if strings.TrimSpace(string(buf)) != "" {
			out = append(out, chunk{part.mine, string(buf)})
		}
	}
	return out[:min(len(out), maxChunks)] // shortcut: 每个会话最多 9999 段（约 600 万字），超出的只剩精确匹配能搜到
}
