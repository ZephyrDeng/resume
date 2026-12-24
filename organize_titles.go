package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

type hint struct{ name, origin, request string }

func lazyPattern(s string) func() *regexp.Regexp {
	return sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(s) })
}

var (
	projectName  = lazyPattern(`^[\pL\pN_][\pL\pN_. +\-]{0,48}$`)
	privateText  = lazyPattern(`(?i)token|secret|password|passwd|api[ _-]?key|bearer|cookie|授权码|密码|密钥|凭据|验证码|私钥|[a-z0-9_-]{20}|\d{8}|--`)
	titleText    = lazyPattern(`^[\pL\pN_ .+#/!·（）()、，-]{2,38}$`)
	shortText    = lazyPattern(`^[\pL\pN_ .，。？！、,?!（）()\-]{8,180}$`)
	genericTitle = lazyPattern(`(?i)^(shell|bash|zsh|pi|claude( code)?|codex|agy|terminal|node|sleep|antigravity|window [a-f0-9]{8})$`)
	claudePath   = lazyPattern(`[^a-zA-Z0-9-]`)
)

func sensitive(s string) bool { return privateText().MatchString(s) || redact(s, 0, len(s)) != s }

func (n naming) cleanTitle(s string) string {
	if sensitive(s) || strings.HasPrefix(strings.TrimSpace(s), "/") {
		return ""
	}
	s = strings.TrimLeftFunc(strings.TrimSpace(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if !titleText().MatchString(s) || genericTitle().MatchString(s) || n.Language == "zh" && !strings.ContainsFunc(s, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
		return ""
	}
	return s
}

func safeRequest(s string) string {
	if !shortText().MatchString(s) || sensitive(s) {
		return ""
	}
	return s
}

func (o *organizer) prompts(p *probe) []string {
	var d struct {
		ID      any
		Content string
	}
	if p.call(o, &d, "format", `{"trim":true,"unwrap":true,"max_bytes":983040}`) != nil || d.ID != nil {
		return nil
	}
	var out []string
	for line := range strings.Lines(d.Content) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "› ") || strings.HasPrefix(line, "❯ ") {
			text := strings.TrimSpace(strings.TrimRight(strings.TrimPrefix(strings.TrimPrefix(line, "› "), "❯ "), " │┃"))
			if len(text) > 0 && utf8.RuneCountInString(text) <= 300 {
				out = append(out, text)
			}
		}
	}
	return out[max(0, len(out)-4):]
}

func (o *organizer) title(p *probe, process proc, index func() map[string]string) hint {
	args := system.args(process.pid)
	app, _ := agentIn(args)
	if app == "" {
		app = programs[strings.TrimLeft(filepath.Base(first(p.Foreground.Argv0, p.Foreground.Name)), "-")]
	}
	cwd := p.Foreground.Cwd
	var name, request string
	var prompts []string
	switch app {
	case "claude":
		name, request = o.claudeTitle(process, cwd)
	case "pi":
		id := recorded(process, app)
		if id == "" {
			id = o.piRecord(p)
		}
		if validUUID(id) {
			dir, depth := piDir()
			if depth == 2 {
				dir = filepath.Join(dir, "-"+strings.ReplaceAll(cwd, "/", "-")+"--")
			}
			files, _ := os.ReadDir(dir)
			var file string
			for _, f := range files {
				if strings.HasSuffix(f.Name(), "_"+id+".jsonl") {
					if file != "" {
						file = ""
						break
					}
					file = filepath.Join(dir, f.Name())
				}
			}
			if file != "" {
				name, request = transcriptTitle(file, app, id, cwd)
			}
		}
	case "codex", "agy":
		id := recorded(process, app)
		if id == "" {
			for _, file := range system.files(process.pid) {
				if m := sessionFile.FindStringSubmatch(file); m != nil {
					if id != "" && id != m[1] {
						return hint{}
					}
					id = m[1]
				}
			}
		}
		if id == "" {
			id = idInArgs(args)
		}
		if app == "agy" {
			name = agyTitle(id, cwd)
		} else {
			if validUUID(id) {
				name = o.cleanTitle(index()[id])
			}
			if name == "" {
				prompts = o.prompts(p)
				name, request = o.codexTitle(id, cwd, prompts, index)
			}
		}
	}
	for _, t := range []hint{{name: name, origin: app}, {name: p.Terminal, origin: "terminal"}} {
		t.name = o.cleanTitle(t.name)
		if t.name != "" && t.name != request && !slices.Contains(prompts, t.name) && t.name != filepath.Base(cwd) {
			return t
		}
	}
	if prompts == nil && app != "" && app != "codex" && len(o.Keywords) > 0 {
		prompts = o.prompts(p)
	}
	h := hint{name: o.terminal(p.repo.name), origin: "fallback", request: safeRequest(request)}
	for _, text := range slices.Backward(prompts) {
		for _, k := range o.Keywords {
			if k.re.MatchString(text) {
				h.name, h.origin = k.Label, "keyword"
				return h
			}
		}
	}
	if app != "" {
		h.name = map[string]string{"claude": "Claude", "codex": "Codex", "pi": "Pi", "agy": "Antigravity"}[app]
		if h.name == "" {
			h.name = app
		}
		if o.Language == "zh" {
			h.name += " 开发"
		} else {
			h.name += " task"
		}
	}
	return h
}

func validUUID(id string) bool { return len(id) == 36 && uuid.FindString(id) == id }

func (o *organizer) piRecord(p *probe) string {
	var d struct {
		Records []struct {
			Trusted, Chosen bool
			Program         string
			Command         []string
		}
	}
	if p.call(o, &d, "program_resume_records") != nil {
		return ""
	}
	var id string
	for _, r := range d.Records {
		c := r.Command
		if r.Trusted && r.Chosen && r.Program == "pi" && len(c) == 3 && filepath.Base(c[0]) == "pi" && c[1] == "--session" {
			if id != "" && id != c[2] {
				return ""
			}
			id = c[2]
		}
	}
	return id
}

func (n naming) claudeTitle(p proc, cwd string) (string, string) {
	base := envPath("CLAUDE_CONFIG_DIR", home+"/.claude")
	var meta struct {
		PID                  int
		SessionID, Cwd, Name string
		StartedAt            int64
	}
	file := fmt.Sprintf("%s/sessions/%d.json", base, p.pid)
	st, err := os.Stat(file)
	if err != nil || readJSON(file, &meta) != nil || meta.PID != p.pid || meta.Cwd != cwd || !validUUID(meta.SessionID) || !recordedFor(p, st.ModTime()) || meta.StartedAt > 0 && !recordedFor(p, time.UnixMilli(meta.StartedAt)) {
		return "", ""
	}
	if n.cleanTitle(meta.Name) != "" {
		return meta.Name, ""
	}
	return transcriptTitle(base+"/projects/"+claudePath().ReplaceAllString(cwd, "-")+"/"+meta.SessionID+".jsonl", "claude", meta.SessionID, cwd)
}

// 只读已确认的会话尾部，复用适配器提取原生字段，避开搜索用的首句标题。
func transcriptTitle(file, agent, id, cwd string) (string, string) {
	f, err := os.Open(file)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	if agent == "pi" {
		var header record
		if json.NewDecoder(io.LimitReader(f, 8192)).Decode(&header) != nil || header.ID != id || header.Cwd != cwd {
			return "", ""
		}
	}
	st, err := f.Stat()
	if err != nil {
		return "", ""
	}
	offset := max(0, st.Size()-524288)
	r := bufio.NewReaderSize(io.NewSectionReader(f, offset, 524288), 8192)
	if offset > 0 {
		r.ReadBytes('\n')
	}
	var s parsed
	var request string
	for {
		line, e := r.ReadBytes('\n')
		var d record
		if len(line) == 0 {
			break
		}
		if len(line) > 8192 || json.Unmarshal(line, &d) != nil {
			request = ""
		} else if agent == "pi" || d.SessionID == id {
			if agent == "claude" && d.Type == "" {
				d.Type = d.Message.Role
			}
			role, content, _ := readers[agent].read(&d, &s)
			if role == "user" && d.Message.Role == "user" && !d.IsMeta && !d.IsCompactSummary && !d.IsSidechain {
				request = ""
				if agent == "pi" || d.Cwd == cwd {
					request = singleText(content)
				}
			}
		}
		if e != nil {
			break
		}
	}
	if s.hidden {
		return "", ""
	}
	return first(s.named, s.title), request
}

func singleText(data []byte) string {
	var text string
	if json.Unmarshal(data, &text) != nil {
		var parts []struct{ Type, Text string }
		if json.Unmarshal(data, &parts) != nil || len(parts) != 1 || parts[0].Type != "text" {
			return ""
		}
		text = parts[0].Text
	}
	return strings.TrimSpace(text)
}

func agyTitle(id, cwd string) string {
	if !validUUID(id) {
		return ""
	}
	rows, err := rowsIn(agyDir()+"/conversation_summaries.db", "SELECT title, workspace_uris uris FROM conversation_summaries WHERE conversation_id=? AND nesting_depth=0", id)
	var dirs []string
	if err == nil && len(rows) == 1 && json.Unmarshal([]byte(rows[0].str("uris")), &dirs) == nil && len(dirs) == 1 && pathOf(dirs[0]) == cwd {
		return rows[0].str("title")
	}
	return ""
}

func codexNames() map[string]string {
	out := map[string]string{}
	eachLine(codexDir()+"/session_index.jsonl", func(line []byte) {
		var d struct {
			ID   string
			Name string `json:"thread_name"`
		}
		if json.Unmarshal(line, &d) == nil {
			out[d.ID] = d.Name
		}
	})
	return out
}

func (n naming) codexTitle(id, cwd string, prompts []string, index func() map[string]string) (string, string) {
	base := codexDir()
	if validUUID(id) {
		if name := n.cleanTitle(index()[id]); name != "" {
			return name, ""
		}
	}
	if id != "" && !validUUID(id) || id == "" && len(prompts) == 0 {
		return "", ""
	}
	db, err := openDB(base + "/state_5.sqlite")
	if err != nil {
		return "", ""
	}
	defer db.Close()
	history, err := openDB(base + "/thread_history_1.sqlite")
	if err != nil && id == "" {
		return "", ""
	}
	if history != nil {
		defer history.Close()
	}
	ids := []string{id}
	if id == "" {
		ids = nil
		locks, _ := os.ReadDir(base + "/thread-writer-locks")
		for _, lock := range locks {
			if v, ok := strings.CutSuffix(lock.Name(), ".lock"); ok && validUUID(v) {
				ids = append(ids, v)
			}
		}
	}
	var name, request string
	matched := false
	for _, candidate := range ids {
		rows, err := rowsOf(db, "SELECT name FROM threads WHERE id=? AND cwd=? AND archived=0", candidate, cwd)
		if err != nil {
			return "", ""
		}
		if len(rows) != 1 {
			continue
		}
		label := first(n.cleanTitle(rows[0].str("name")), n.cleanTitle(index()[candidate]))
		if id != "" && label != "" {
			return label, ""
		}
		if history == nil {
			continue
		}
		last, err := rowsOf(history, "SELECT item_json FROM thread_items WHERE thread_id=? AND item_type='userMessage' ORDER BY rollout_ordinal DESC LIMIT 1", candidate)
		if err != nil {
			return "", ""
		}
		var item struct{ Content json.RawMessage }
		if len(last) != 1 || json.Unmarshal([]byte(last[0].str("item_json")), &item) != nil {
			continue
		}
		text := singleText(item.Content)
		for _, prompt := range prompts {
			n := utf8.RuneCountInString(prompt)
			if n >= 8 && text == prompt || n >= 32 && strings.HasPrefix(text, prompt) {
				if matched {
					return "", ""
				}
				matched = true
				name = label
				if text == prompt {
					request = text
				}
				break
			}
		}
	}
	return name, request
}
