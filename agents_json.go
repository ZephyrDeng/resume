package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// 会话存成 JSON 文件的几家。claude、codex、pi、agy 在 parse.go

func parseAgy(file string) (*parsed, error) {
	if strings.HasSuffix(file, ".db") {
		return parseAgyDB(file)
	}
	s, err := parse("agy", file)
	s.id = agyID(file)
	if err == nil && len(s.prompts) == 0 { // 个别记录里缺了提问，库里有
		if full, err := parseAgyDB(agyDir() + "/conversations/" + s.id + ".db"); err == nil && len(full.prompts) > 0 {
			return full, nil
		}
	}
	return s, err
}

// 目录名里存着工作目录，用 %2F 代替 /
func fromEncoded(name string) string {
	if p, err := url.PathUnescape(name); err == nil && filepath.IsAbs(p) {
		return p
	}
	return ""
}

// 边生成边写入的对话：同一句话分成很多段，还可能撤回到前面某一句
type draft struct {
	role, text, key string // key 相同的连续几段是同一句
	at              int64
}

func (s *parsed) sayAll(list []draft) {
	for _, d := range list {
		s.say(d.role, d.text, d.at)
	}
}

func parseGrok(file string) (*parsed, error) {
	dir := filepath.Dir(file)
	var info struct {
		Info           struct{ ID, Cwd string }
		GeneratedTitle string `json:"generated_title"`
		SessionSummary string `json:"session_summary"`
		SessionKind    string `json:"session_kind"`
		HeadBranch     string `json:"head_branch"`
		Hidden         *bool
		UpdatedAt      string `json:"updated_at"`
	}
	if err := readJSON(dir+"/summary.json", &info); err != nil {
		return nil, err
	}
	s := &parsed{id: first(info.Info.ID, filepath.Base(dir)), cwd: first(info.Info.Cwd, fromEncoded(filepath.Base(filepath.Dir(dir)))),
		branch: info.HeadBranch, title: first(strings.TrimSpace(info.GeneratedTitle), info.SessionSummary)}
	if s.hidden = strings.HasPrefix(info.SessionKind, "subagent"); info.Hidden != nil {
		s.hidden = *info.Hidden
	}
	if s.hidden {
		return s, nil
	}
	var said []draft
	var turns []int // 第几次提问在 said 的哪里
	open := false   // 最后一句还没说完
	err := eachLine(file, func(line []byte) {
		if !bytes.Contains(line, []byte("message_chunk")) && !bytes.Contains(line, []byte("rewind_marker")) {
			if bytes.Contains(line, []byte(`"tool_call"`)) {
				open = false
				var call struct {
					Params struct {
						SessionID string
						Update    struct {
							SessionUpdate, Kind string
							RawInput            json.RawMessage
						}
					}
				}
				if len(line) < 128<<10 && decode(line, &call) && call.Params.Update.SessionUpdate == "tool_call" && (call.Params.SessionID == "" || call.Params.SessionID == s.id) {
					s.call(call.Params.Update.Kind, call.Params.Update.RawInput)
				}
			} // 中间去调了工具，就是另一句了
			return
		}
		var d struct {
			Timestamp json.RawMessage
			Params    struct {
				Meta   struct{ PromptID string } `json:"_meta"`
				Update struct {
					SessionUpdate string
					Content       json.RawMessage
					Target        *int `json:"target_prompt_index"`
					Meta          struct {
						PromptIndex        json.Number
						HideFromScrollback bool
					} `json:"_meta"`
				}
			}
		}
		if !decode(line, &d) {
			return
		}
		u := d.Params.Update
		var c struct {
			Text string
			Meta struct{ BashCommand any } `json:"_meta"`
		}
		decode(u.Content, &c)
		role, key := "user", "u"+u.Meta.PromptIndex.String()
		switch u.SessionUpdate {
		case "user_message_chunk":
			if u.Meta.HideFromScrollback || c.Meta.BashCommand != nil { // 自动补发的消息、直接敲的 shell 命令
				open = false
				return
			}
		case "agent_message_chunk":
			role, key = "assistant", "a"+d.Params.Meta.PromptID
		case "rewind_marker":
			if t := u.Target; t != nil && *t >= 0 && *t < len(turns) {
				said, turns = said[:turns[*t]], turns[:*t]
			}
			open = false
			return
		default:
			return
		}
		text := first(c.Text, textOf(u.Content))
		if text == "" {
			return
		}
		var at int64
		var n float64
		var iso string
		if json.Unmarshal(d.Timestamp, &n) == nil {
			at = millis(n)
		} else if json.Unmarshal(d.Timestamp, &iso) == nil {
			at = clock(iso)
		}
		if n := len(said); open && n > 0 && said[n-1].key == key {
			said[n-1].text += text
			said[n-1].at = at
			return
		}
		if role == "user" {
			turns = append(turns, len(said))
		}
		said, open = append(said, draft{role, text, key, at}), true
	})
	s.sayAll(said)
	s.t = max(s.t, clock(info.UpdatedAt))
	return s, errors.Join(err, s.untimed(file))
}

func parseCopilot(file string) (*parsed, error) {
	dir := filepath.Dir(file)
	s := &parsed{id: filepath.Base(dir)}
	if dir == copilotDir() {
		s.id = strings.TrimSuffix(filepath.Base(file), ".jsonl")
		dir += "/" + s.id
	} else if _, err := os.Stat(dir + "/.detached"); err == nil { // 后台维护，copilot 自己也不列出来
		s.hidden = true
		return s, nil
	}
	err := eachLine(file, func(line []byte) {
		var d struct {
			Type, AgentID, Timestamp string
			Data                     struct {
				SessionID, AgentID, ParentToolCallID, Title, Content, InfoType, Message, ToolName string
				Arguments                                                                         json.RawMessage
				Detached                                                                          string `json:"detachedFromSpawningParentSessionId"`
				Context                                                                           struct{ Cwd, Branch string }
			}
		}
		if !decode(line, &d) || d.AgentID+d.Data.AgentID+d.Data.ParentToolCallID != "" { // 子 agent 说的
			return
		}
		switch d.Type {
		case "tool.execution_start":
			s.call(d.Data.ToolName, d.Data.Arguments)
		case "session.start":
			s.id, s.cwd, s.branch = first(d.Data.SessionID, s.id), first(s.cwd, d.Data.Context.Cwd), first(s.branch, d.Data.Context.Branch)
			s.hidden = s.hidden || d.Data.Detached != ""
		case "session.info":
			if _, rest, ok := strings.Cut(d.Data.Message, "Folder /"); ok && s.cwd == "" && d.Data.InfoType == "folder_trust" {
				s.cwd = "/" + strings.Fields(rest + " ")[0]
			}
		case "session.title_changed":
			s.title = first(strings.TrimSpace(d.Data.Title), s.title)
		case "user.message", "assistant.message":
			s.say(strings.TrimSuffix(d.Type, ".message"), d.Data.Content, clock(d.Timestamp))
		}
	})
	s.named = workspaceName(dir + "/workspace.yaml")
	return s, errors.Join(err, s.untimed(file))
}

// workspace.yaml 里的 name，旧版叫 summary。只认写在一行里的；写成多行的是照抄第一句话，不如用原话
func workspaceName(file string) string {
	b, _ := os.ReadFile(file)
	lines, found := strings.Split(string(b), "\n"), map[string]string{}
	for i, l := range lines {
		k, v, _ := strings.Cut(l, ":")
		if v = strings.TrimSpace(v); v == "" || i+1 < len(lines) && strings.HasPrefix(lines[i+1], " ") {
			continue
		}
		switch {
		case v[0] == '"':
			if json.Unmarshal([]byte(v), &v) != nil {
				continue
			}
		case v[0] == '\'':
			v = strings.ReplaceAll(strings.Trim(v, "'"), "''", "'")
		case strings.ContainsRune("|>[{&*!%@`~", rune(v[0])) || v == "null":
			continue
		}
		found[k] = strings.TrimSpace(v)
	}
	return first(found["name"], found["summary"])
}

func parseVSCode(file string) (*parsed, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	if strings.HasSuffix(file, ".jsonl") {
		if b, err = replay(b); err != nil {
			return nil, err
		}
	}
	var d struct {
		SessionID, CustomTitle        string
		LastMessageDate, CreationDate float64
		Requests                      []struct {
			Timestamp float64
			Message   struct{ Text string }
			Response  []struct {
				Kind, ToolID string
				Value        json.RawMessage
			}
			ContentReferences []struct {
				Reference struct{ URI struct{ FsPath string } }
			}
		}
	}
	if !decode(b, &d) {
		return nil, errors.New("不是 JSON")
	}
	name := filepath.Base(file)
	s := &parsed{id: first(d.SessionID, strings.TrimSuffix(name, filepath.Ext(name))), title: d.CustomTitle, t: int64(max(d.LastMessageDate, d.CreationDate))}
	var in struct{ Folder string }
	readJSON(filepath.Dir(filepath.Dir(file))+"/workspace.json", &in)
	s.cwd = pathOf(in.Folder)
	for _, r := range d.Requests {
		for _, c := range r.ContentReferences {
			if p := c.Reference.URI.FsPath; s.cwd == "" && p != "" {
				s.cwd = filepath.Dir(p)
			}
		}
		s.say("user", r.Message.Text, int64(r.Timestamp))
		var reply strings.Builder // 一次回复被文件链接、工具调用切成很多段，正文是没有 kind 的那些
		for _, p := range r.Response {
			var text string
			if p.Kind == "toolInvocationSerialized" {
				s.call(p.ToolID, nil)
			}
			if p.Kind == "" && json.Unmarshal(p.Value, &text) == nil {
				reply.WriteString(text)
			}
		}
		s.say("assistant", reply.String(), int64(r.Timestamp))
	}
	return s, s.untimed(file)
}

// VS Code 1.109 起记的是改动：0 全文，1 改一处，2 往数组后面加（先截到 i 个），3 删一处。按顺序重做一遍
func replay(b []byte) ([]byte, error) {
	var state any
	bad := errors.New("会话日志对不上")
	lines := bytes.Split(bytes.TrimSpace(b), []byte("\n"))
	for n, line := range lines {
		var d struct {
			Kind int
			K    []any
			V    any
			I    *int
		}
		if json.Unmarshal(line, &d) != nil {
			if n == len(lines)-1 && state != nil { // 正在写入
				break
			}
			return nil, bad
		}
		if d.Kind == 0 {
			state = d.V
			continue
		}
		if len(d.K) == 0 {
			continue
		}
		var err error
		if state, err = edit(state, d.K, func(old any) any {
			if d.Kind != 2 {
				return d.V
			}
			list, _ := old.([]any)
			if d.I != nil && *d.I >= 0 && *d.I < len(list) {
				list = list[:*d.I]
			}
			more, _ := d.V.([]any)
			return append(list, more...)
		}); err != nil {
			return nil, err
		}
	}
	if state == nil {
		return nil, bad
	}
	return json.Marshal(state)
}

func edit(v any, path []any, change func(any) any) (any, error) {
	if len(path) == 0 {
		return change(v), nil
	}
	var err error
	switch at := path[0].(type) {
	case string:
		if m, ok := v.(map[string]any); ok {
			m[at], err = edit(m[at], path[1:], change)
			return m, err
		}
	case float64:
		if list, ok := v.([]any); ok && at >= 0 && int(at) <= len(list) {
			if int(at) == len(list) {
				list = append(list, nil)
			}
			list[int(at)], err = edit(list[int(at)], path[1:], change)
			return list, err
		}
	}
	return nil, errors.New("会话日志对不上")
}

func parseKimi(file string) (*parsed, error) {
	dir := filepath.Dir(file)
	if filepath.Base(dir) == "session-meta" { // 旧版
		dir = filepath.Dir(dir)
	}
	var state struct {
		Title, CustomTitle, Cwd, WorkDir, LastPrompt string
		IsCustomTitle                                *bool
		Custom                                       struct{ Cwd string }
		CreatedAt, UpdatedAt                         any
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	if !decode(b, &state) {
		return nil, errors.New("不是 JSON")
	}
	s := &parsed{id: filepath.Base(dir), cwd: first(state.Cwd, state.WorkDir, state.Custom.Cwd), title: first(state.CustomTitle, state.Title)}
	if state.IsCustomTitle != nil { // 新版的标题只在 title 里
		s.title = state.Title
	}
	for _, v := range []any{state.CreatedAt, state.UpdatedAt} {
		switch v := v.(type) {
		case float64:
			s.t = max(s.t, millis(v))
		case string:
			s.t = max(s.t, clock(v))
		}
	}

	var said []draft
	floor, undone := 0, false // 清空之前的话不能再撤回
	err = eachLine(dir+"/agents/main/wire.jsonl", func(line []byte) {
		var d struct {
			Type    string
			Time    float64
			Count   int
			Message struct {
				Role      string
				Content   json.RawMessage
				ToolCalls json.RawMessage `json:"tool_calls"`
				Origin    struct{ Kind, Phase, Trigger, SkillName, SkillArgs, PluginID, CommandName, CommandArgs string }
			}
			Event struct {
				Type, StepUUID string
				Part           struct{ Type, Text string }
			}
			Summary, ContextSummary json.RawMessage
		}
		if !decode(line, &d) {
			return
		}
		switch at := millis(d.Time); d.Type {
		case "context.append_message":
			m, text := d.Message, textOf(d.Message.Content)
			switch o := m.Origin; o.Kind {
			case "injection":
				return
			case "skill_activation":
				text = "/" + o.SkillName + " " + o.SkillArgs
			case "plugin_command":
				text = "/" + o.PluginID + ":" + o.CommandName + " " + o.CommandArgs
			case "shell_command":
				if o.Phase == "output" {
					return
				}
				text = bashInput.Replace(text)
			case "compaction_summary":
				m.Role = "assistant"
			case "", "user":
			default: // 别的都是自动发的，不算真人说的
				if m.Role == "user" {
					return
				}
			}
			if o := m.Origin; (o.Kind == "skill_activation" || o.Kind == "plugin_command") && o.Trigger != "user-slash" {
				return
			}
			if m.Role == "assistant" {
				s.parts(m.ToolCalls, "openai")
			}
			said = append(said, draft{role: m.Role, text: text, key: m.Origin.Kind, at: at})
		case "context.append_loop_event":
			if e := d.Event; e.Type == "content.part" && e.Part.Type == "text" {
				if n := len(said); n > floor && said[n-1].key == "step:"+e.StepUUID {
					said[n-1].text += e.Part.Text
				} else {
					said = append(said, draft{"assistant", e.Part.Text, "step:" + e.StepUUID, at})
				}
			}
		case "context.apply_compaction":
			var full struct{ Content json.RawMessage }
			decode(d.Summary, &full)
			said = append(said, draft{"assistant", first(textOf(d.Summary), textOf(d.ContextSummary), textOf(full.Content)), "compaction_summary", at})
		case "context.undo":
			for left := d.Count; left > 0 && len(said) > floor && said[len(said)-1].key != "compaction_summary"; {
				if last := said[len(said)-1]; last.role == "user" && last.key != "shell_command" {
					left--
				}
				said, undone = said[:len(said)-1], true
			}
		case "context.clear":
			floor, undone = len(said), true
		}
	})
	if s.sayAll(said); len(s.prompts) == 0 && !undone {
		s.say("user", state.LastPrompt, 0)
	}
	if errors.Is(err, fs.ErrNotExist) { // 刚建的会话还没有对话记录
		err = nil
	}
	return s, errors.Join(err, s.untimed(file))
}

var bashInput = strings.NewReplacer("<bash-input>", "", "</bash-input>", "", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&amp;", "&")

func parseFx(file string) (*parsed, error) {
	dir := filepath.Dir(file)
	type meta struct {
		ID, Title string
		Root      string `json:"workspace_root"`
		Origin    string `json:"origin_workspace_root"`
		Child     bool   `json:"subagent_child"`
		Updated   int64  `json:"updated_at_ms"`
	}
	var info, old meta // 旧版的标题在 display.json
	if err := readJSON(dir+"/session.json", &info); err != nil {
		return nil, err
	}
	readJSON(dir+"/display.json", &old)
	s := &parsed{id: first(info.ID, filepath.Base(dir)), title: first(strings.TrimSpace(info.Title), old.Title), cwd: first(info.Root, info.Origin), hidden: info.Child, t: info.Updated}
	err := eachLine(file, func(line []byte) {
		var d struct {
			At      int64 `json:"timestamp_ms"`
			Payload struct {
				Turn struct {
					User      struct{ Text string }
					Assistant string
					Execution struct {
						Steps []struct {
							Calls []struct {
								Name string
								Args json.RawMessage `json:"arguments_json"`
							} `json:"tool_calls"`
						} `json:"tool_steps"`
					}
				}
			}
			Event struct {
				User, Steering, Assistant struct{ Text string }
				Interrupted               struct {
					Text string `json:"partial_text"`
				}
			}
		}
		if decode(line, &d) {
			turn := d.Payload.Turn
			for _, step := range turn.Execution.Steps {
				for _, call := range step.Calls {
					s.call(call.Name, call.Args)
				}
			}
			s.say("user", first(d.Event.User.Text, d.Event.Steering.Text, turn.User.Text), d.At)
			s.say("assistant", first(d.Event.Assistant.Text, d.Event.Interrupted.Text, turn.Assistant), d.At)
		}
	})
	return s, errors.Join(err, s.untimed(file))
}

func parseVibe(file string) (*parsed, error) {
	dir := filepath.Dir(file)
	if filepath.Base(file) == "CURRENT" {
		return parseUnifiedVibe(dir)
	}
	var info struct {
		ID, Title   string
		SessionID   string `json:"session_id"`
		Start       string `json:"start_time"`
		End         string `json:"end_time"`
		AutoApprove bool   `json:"auto_approve"`
		Environment struct {
			Dir string `json:"working_directory"`
		}
		Config struct {
			AutoApprove bool `json:"auto_approve"`
		}
		Profile struct{ Name string } `json:"agent_profile"`
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	if !decode(b, &info) {
		return nil, errors.New("不是 JSON")
	}
	s := &parsed{id: first(info.SessionID, filepath.Base(dir)), title: info.Title, cwd: info.Environment.Dir, t: max(clock(info.Start), clock(info.End)),
		yolo: info.AutoApprove || info.Config.AutoApprove || info.Profile.Name == "auto-approve"}
	err = eachLine(dir+"/messages.jsonl", func(line []byte) {
		var m struct {
			Role      string
			Content   json.RawMessage
			ToolCalls json.RawMessage `json:"tool_calls"`
		}
		if decode(line, &m) {
			if m.Role == "assistant" {
				s.parts(m.ToolCalls, "openai")
			}
			s.say(m.Role, textOf(m.Content), 0)
		}
	})
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return s, errors.Join(err, s.untimed(file))
}

type vibeEntry struct {
	Type, ID, Role string
	Content        json.RawMessage
}

type vibeSnapshot struct {
	Session struct {
		Title                string
		CreatedAt, UpdatedAt int64
	}
	History struct{ Entries []vibeEntry }
}

// vibe 2：generations 里是某一刻的全文，之后的改动追加在 journal 里
func parseUnifiedVibe(dir string) (*parsed, error) {
	var now struct{ Generation string }
	var files struct {
		Runtime struct{ Path string } `json:"runtime_state"`
		State   struct {
			Path   string
			Chunks []string
		} `json:"projection_state"`
		Journal struct{ Path string } `json:"recovery_journal_segment"`
	}
	var run struct {
		Lifetime string `json:"storage_lifetime"`
		Meta     struct {
			Cwd   string
			Agent string `json:"agent_name"`
		} `json:"session_metadata"`
		Identity struct{ Kind string }
	}
	var state struct{ Snapshot vibeSnapshot }
	if err := readJSON(dir+"/CURRENT", &now); err != nil {
		return nil, err
	}
	at := dir + "/generations/" + filepath.Base(now.Generation) + "/"
	if err := readJSON(at+"manifest.json", &files); err != nil {
		return nil, err
	}
	if err := readJSON(at+filepath.Base(files.Runtime.Path), &run); err != nil {
		return nil, err
	}
	s := &parsed{id: filepath.Base(dir), cwd: run.Meta.Cwd, yolo: run.Meta.Agent == "auto-approve", hidden: run.Identity.Kind == "subagent" || run.Lifetime == "ephemeral"}
	if s.hidden {
		return s, nil
	}
	if err := readJSON(at+filepath.Base(files.State.Path), &state); err != nil {
		return nil, err
	}
	all := &state.Snapshot
	for _, c := range files.State.Chunks { // 历史太长时另存成几块
		var part []vibeEntry
		if err := readJSON(dir+"/chunks/"+filepath.Base(c)+".json", &part); err != nil {
			return nil, err
		}
		all.History.Entries = append(all.History.Entries, part...)
	}
	err := eachLine(dir+"/journal/"+filepath.Base(files.Journal.Path), func(line []byte) {
		if !bytes.Contains(line, []byte(`"projection_`)) {
			return
		}
		var d struct {
			Type    string
			Payload struct {
				Snapshot vibeSnapshot
				Delta    []struct {
					Op, ID  string
					Entry   vibeEntry
					Entries []vibeEntry
					State   vibeSnapshot
				}
			}
		}
		if !decode(line, &d) { // 最后一行可能还没写完
			return
		}
		if d.Type == "projection_advanced" {
			*all = d.Payload.Snapshot
		}
		for _, op := range d.Payload.Delta {
			list := all.History.Entries
			switch op.Op {
			case "append_entry":
				all.History.Entries = append(list, op.Entry)
			case "set_history_entries":
				all.History.Entries = op.Entries
			case "set_envelope":
				all.Session = op.State.Session
			case "replace_entry", "remove_entry":
				for i, e := range list {
					if e.ID != op.ID {
						continue
					}
					if op.Op == "replace_entry" {
						list[i] = op.Entry
					} else {
						all.History.Entries = append(list[:i:i], list[i+1:]...)
					}
					break
				}
			}
		}
	})
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	for _, e := range all.History.Entries {
		if e.Type == "message" {
			s.say(e.Role, textOf(e.Content), 0)
		}
	}
	s.title, s.t = all.Session.Title, max(all.Session.CreatedAt, all.Session.UpdatedAt)
	return s, errors.Join(err, s.untimed(dir+"/CURRENT"))
}
