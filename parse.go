package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/klauspost/compress/zstd"
	"golang.org/x/text/unicode/norm"
)

// 解析：只留真人输入和 agent 正文，丢掉注入的技能清单、系统提醒、工具输出

type parsed struct {
	calls                                 strings.Builder
	id, cwd, branch, title, named, origin string
	hidden, yolo, subagent                bool
	t                                     int64 // 最后一条消息的毫秒时间戳
	prompts, replies                      []string
	mine                                  []bool // 按发言顺序，每条是不是你说的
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
		ID, Cwd, Type, Role     string
		Source, Content, Output json.RawMessage
		Git                     struct {
			Branch        string
			RepositoryURL string `json:"repository_url"`
		}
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
		if (d.Type != "user" && d.Type != "assistant") || d.IsSidechain && !s.subagent {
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
		if d.Type == "assistant" && s.id == d.SessionID {
			s.parts(d.Message.Content, "claude")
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
			s.subagent = s.subagent || strings.HasPrefix(s.named, "subagent-")
			s.hidden = s.hidden || s.subagent
		case "message":
			if d.Message.Role == "assistant" {
				s.parts(d.Message.Content, "pi")
			}
			return d.Message.Role, d.Message.Content, d.Timestamp
		}
		return "", nil, ""
	}},
	"codex": {[]string{`"session_meta"`, `"type":"message"`}, func(d *record, s *parsed) (string, json.RawMessage, string) {
		p := &d.Payload
		if d.Type == "session_meta" && s.id == "" {
			s.id, s.cwd, s.branch = p.ID, p.Cwd, p.Git.Branch
			s.origin = originKey(p.Git.RepositoryURL)
			src := string(p.Source)
			if strings.HasPrefix(src, "{") {
				var source struct{ Subagent json.RawMessage }
				s.subagent = json.Unmarshal(p.Source, &source) == nil && len(source.Subagent) > 0 && string(source.Subagent) != "null"
			}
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

// Also accept non-minified records without treating arbitrary spaced
// output payloads as messages.
var spacedRecords = func() map[string][]string {
	m := map[string][]string{}
	for name, rd := range readers {
		for _, w := range rd.wanted {
			if v := strings.Replace(w, "\":\"", "\": \"", 1); v != w {
				m[name] = append(m[name], v)
			}
		}
	}
	return m
}()

func parse(agent, file string) (*parsed, error) {
	rd, s := readers[agent], &parsed{}
	if agent == "claude" && strings.HasPrefix(filepath.Base(file), "agent-") {
		s.subagent, s.hidden = true, true
	}
	err := eachLine(file, func(line []byte) {
		if agent == "codex" && s.id != "" && len(line) < 128<<10 && bytes.Contains(line, []byte(`"function_call"`)) {
			var c struct {
				Type    string
				Payload toolPart
			}
			if json.Unmarshal(line, &c) == nil && c.Type == "response_item" && c.Payload.Type == "function_call" {
				s.call(c.Payload.Name, c.Payload.Arguments)
				return
			}
		}
		for _, w := range rd.wanted {
			if bytes.Contains(line, []byte(w)) {
				s.add(line, rd.read)
				return
			}
		}
		for _, w := range spacedRecords[agent] {
			if bytes.Contains(line, []byte(w)) {
				s.add(line, rd.read)
				return
			}
		}
	})
	if s.subagent && agent == "claude" {
		s.id = strings.TrimSuffix(strings.TrimSuffix(filepath.Base(file), ".zst"), ".jsonl")
	}
	return s, err
}

func eachLine(file string, use func(line []byte)) error {
	return readUntil(file, func(b []byte) bool { use(b); return false })
}

func readUntil(file string, done func(line []byte) bool) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	var in io.Reader = f
	if strings.HasSuffix(file, ".zst") {
		z, err := zstd.NewReader(f, zstd.WithDecoderConcurrency(1))
		if err != nil {
			return err
		}
		defer z.Close()
		in = z
	}
	for lines := bufio.NewReaderSize(in, 1<<16); ; {
		line, err := lines.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return err
		}
		if done(line) || err == io.EOF {
			return nil
		}
	}
}

func (s *parsed) add(line []byte, read func(*record, *parsed) (string, json.RawMessage, string)) {
	var d record
	if !decode(line, &d) { // 正在写入的最后一行可能不完整
		return
	}
	role, content, at := read(&d, s)
	s.say(role, textOf(content), clock(at))
}

// 记下一句话。at 是毫秒，不知道就填 0
func (s *parsed) say(role, text string, at int64) {
	if role != "user" && role != "assistant" {
		return
	}
	if text = clean(text); text == "" {
		return
	}
	s.mine = append(s.mine, role == "user")
	if role == "user" {
		s.prompts = append(s.prompts, text)
	} else {
		s.replies = append(s.replies, text)
	}
	s.t = max(s.t, at)
}

// 存成「长度<<1 | 是不是你说的」，配合拼在一起的 prompts、replies 就能还原对话
func (s *parsed) turns() (out []byte) {
	p, r := s.prompts, s.replies
	for _, mine := range s.mine {
		if mine {
			out, p = binary.AppendUvarint(out, uint64(len(p[0])<<1|1)), p[1:]
		} else {
			out, r = binary.AppendUvarint(out, uint64(len(r[0])<<1)), r[1:]
		}
	}
	return
}

// 会话里没记时间的，用文件的修改时间
func (s *parsed) untimed(file string) error {
	if s.t != 0 {
		return nil
	}
	st, err := os.Stat(file)
	if err == nil {
		s.t = st.ModTime().UnixMilli()
	}
	return err
}

func clock(at string) int64 {
	if t, err := time.Parse(time.RFC3339, at); err == nil {
		return t.UnixMilli()
	}
	return 0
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

// 分词与分段

// 中日韩文字没有空格可依，按相邻两字切
func isCJK(c rune) bool {
	return c >= 0x3400 && c <= 0x9fff || c >= 0xac00 && c <= 0xd7a3 || c > 0x3040 && c < 0x3100 && c != '・'
}

func inWord(c rune) bool {
	return unicode.IsLetter(c) || unicode.IsNumber(c) || unicode.Is(unicode.Mn, c)
}

func sameWord(a, b rune) bool { return inWord(a) && inWord(b) && isCJK(a) == isCJK(b) }

// 依次给出相邻两字的中日韩文字、连续的字母数字；每个词都是 t 里的一截
func tokens(t string) iter.Seq[string] {
	return func(yield func(string) bool) {
		from, last, run := -1, 0, 0 // 字母数字的起点；上一个汉字的位置、连着几个
		for i, c := range t {
			if isCJK(c) {
				if from >= 0 && !yield(t[from:i]) || run > 0 && !yield(t[last:i+utf8.RuneLen(c)]) {
					return
				}
				from, last, run = -1, i, run+1
				continue
			}
			if run == 1 && !yield(t[last:i]) {
				return
			}
			run = 0
			if inWord(c) {
				if from < 0 {
					from = i
				}
			} else if from >= 0 {
				if !yield(t[from:i]) {
					return
				}
				from = -1
			}
		}
		if from >= 0 {
			yield(t[from:])
		} else if run == 1 {
			yield(t[last:])
		}
	}
}

// 去掉拉丁字母的重音符号：é → e
func unaccent(t string) string {
	accent := func(c rune) bool { return c >= 0xc0 && c < 0x370 || c >= 0x1e00 && c < 0x1f00 }
	if strings.IndexFunc(t, accent) < 0 {
		return t
	}
	return strings.Map(func(c rune) rune {
		if c >= 0x300 && c < 0x370 {
			return -1 // 单独的重音符号
		}
		if accent(c) {
			c, _ = utf8.DecodeRune(norm.NFD.Bytes([]byte(string(c))))
		}
		return c
	}, t)
}

type chunk struct {
	mine bool
	text string
}

// 相邻的短消息并成一段，长消息每 600 字左右切开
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
				end := 600
				for end < 900 && sameWord(buf[end-1], buf[end]) { // 从词的中间切开，这个词就搜不到了
					end++
				}
				out = append(out, chunk{part.mine, string(buf[:end])})
				buf = buf[end:]
			}
		}
		if strings.TrimSpace(string(buf)) != "" {
			out = append(out, chunk{part.mine, string(buf)})
		}
	}
	return out
}
