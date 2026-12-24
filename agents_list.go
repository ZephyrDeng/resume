package main

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// 顺序就是界面上的顺序
var agents = []*agent{
	{name: "claude", color: 173,
		list:  func() []unit { return walk("claude", envPath("CLAUDE_CONFIG_DIR", home+"/.claude")+"/projects", 2, 2) }, // 第三层起是子 agent 的记录
		parse: func(f string) (*parsed, error) { return parse("claude", f) },
		command: func(s *session) []string {
			return with(s.yolo, []string{"claude", "--resume", s.id}, "--dangerously-skip-permissions")
		}},
	{name: "codex", color: 255,
		list:    func() []unit { return walk("codex", codexDir()+"/sessions", 1, 9) },
		parse:   func(f string) (*parsed, error) { return parse("codex", f) },
		command: func(s *session) []string { return []string{"codex", "resume", s.id} }},
	{name: "pi", color: 210,
		list:    func() []unit { dir, depth := piDir(); return walk("pi", dir, depth, depth) },
		parse:   func(f string) (*parsed, error) { return parse("pi", f) },
		command: func(s *session) []string { return []string{"pi", "--session", s.file} }},
	{name: "agy", color: 75, list: listAgy, parse: parseAgy,
		command: func(s *session) []string { return []string{"agy", "--conversation", s.id} }},
	{name: "cursor", color: 254,
		list: func() []unit {
			return inDirs("cursor", home+"/.cursor/chats", 2, "store.db", "store.db-wal", "meta.json")
		},
		parse: parseCursor,
		command: func(s *session) []string {
			return with(s.yolo, []string{"cursor-agent", "--resume", s.id}, "--yolo")
		}},
	{name: "grok", color: 255,
		list: func() []unit {
			return inDirs("grok", envPath("GROK_HOME", home+"/.grok")+"/sessions", 2, "updates.jsonl", "summary.json")
		},
		parse:   parseGrok,
		command: func(s *session) []string { return []string{"grok", "--resume", s.id} }},
	{name: "copilot", color: 141, list: listCopilot, parse: parseCopilot,
		command: func(s *session) []string { return []string{"copilot", "--resume", s.id} }},
	{name: "copilot-vscode", color: 141, list: listVSCode, parse: parseVSCode,
		command: func(s *session) []string { return []string{"code", s.cwd} }}, // 没有打开某个聊天的命令
	{name: "opencode", color: 250, list: listOpenCode, expand: expandOpenCode, parse: parseOpenCode,
		command: func(s *session) []string { return []string{"opencode", s.cwd, "--session", s.id} }},
	{name: "crush", color: 141, list: listCrush, expand: expandCrush, parse: parseCrush,
		command: func(s *session) []string { return []string{"crush", "--session", s.id} }},
	{name: "kimi", color: 39,
		list: func() []unit {
			root := kimiDir() + "/sessions"
			return append(inDirs("kimi", root, 2, "state.json", "agents/main/wire.jsonl"),
				inDirs("kimi", root, 2, "session-meta/state.json", "agents/main/wire.jsonl")...)
		},
		parse:   parseKimi,
		command: func(s *session) []string { return []string{"kimi", "--session", s.id} }},
	{name: "hermes", color: 220,
		list: func() []unit { return dbUnit("hermes", envPath("HERMES_HOME", home+"/.hermes")+"/state.db") }, expand: expandHermes, parse: parseHermes,
		command: func(s *session) []string { return []string{"hermes", "--resume", s.id} }},
	{name: "vibe", color: 208, list: listVibe, parse: parseVibe,
		command: func(s *session) []string {
			return with(s.yolo, []string{"vibe", "--resume", s.id}, "--agent", "auto-approve")
		}},
	{name: "fx", color: 255,
		list: func() []unit {
			return inDirs("fx", absPath("FX_HOME", home+"/.fx")+"/sessions", 1, "events.jsonl", "session.json", "display.json")
		},
		parse:   parseFx,
		command: func(s *session) []string { return []string{"fx", "resume", "--id", s.id} }},
}

func with(yes bool, command []string, flags ...string) []string {
	if yes {
		return append(command, flags...)
	}
	return command
}

// 环境变量指定的目录，空的不算
func envPath(name, fallback string) string {
	p := os.Getenv(name)
	if strings.TrimSpace(p) == "" {
		return fallback
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		p = home + p[1:]
	}
	return strings.TrimRight(p, "/")
}

func absPath(name, fallback string) string {
	if p := envPath(name, fallback); filepath.IsAbs(p) {
		return p
	}
	return fallback
}

func codexDir() string { return envPath("CODEX_HOME", home+"/.codex") }
func agyDir() string   { return home + "/.gemini/antigravity-cli" }
func kimiDir() string  { return envPath("KIMI_CODE_HOME", home+"/.kimi-code") }
func dataDir() string  { return absPath("XDG_DATA_HOME", home+"/.local/share") }

// pi 的会话目录；默认按工作目录分子目录，自己指定的目录直接放文件
func piDir() (dir string, depth int) {
	if dir := envPath("PI_CODING_AGENT_SESSION_DIR", ""); dir != "" {
		return dir, 1
	}
	base := envPath("PI_CODING_AGENT_DIR", home+"/.pi/agent")
	var set struct{ SessionDir string }
	if readJSON(base+"/settings.json", &set); strings.TrimSpace(set.SessionDir) != "" {
		if strings.HasPrefix(set.SessionDir, "~/") {
			set.SessionDir = home + set.SessionDir[1:]
		}
		return set.SessionDir, 1
	}
	return base + "/sessions", 2
}

// root 下第 from 到 to 层的 jsonl，root 里的文件算第 1 层
func walk(agent, root string, from, to int) (out []unit) {
	dirs := []string{root}
	for depth := 1; depth <= to && len(dirs) > 0; depth++ {
		lists := make([][]entry, len(dirs))
		parallel(len(dirs), func(i int) { lists[i] = readDir(dirs[i]) })
		// The final depth holds most session files. Reserve once to avoid
		// repeatedly copying the entire result when refreshing large homes.
		if depth == to {
			n := 0
			for _, list := range lists {
				n += len(list)
			}
			if n > 128 {
				out = slices.Grow(out, n)
			}
		}
		var next []string
		for i, list := range lists {
			for _, e := range list {
				if e.dir {
					next = append(next, dirs[i]+"/"+e.name)
				} else if depth >= from && isJSONL(e.name) {
					out = append(out, unit{agent, dirs[i] + "/" + e.name, stampOf(e.mtime, e.size)})
				}
			}
		}
		dirs = next
	}
	return
}

// root 下第 depth 层的每个目录是一个会话，由 main 和 also 这几个文件组成
func inDirs(agent, root string, depth int, main string, also ...string) []unit {
	dirs := []string{root}
	for range depth {
		var next []string
		for _, d := range dirs {
			for _, e := range readDir(d) {
				if e.dir && e.name[0] != '.' {
					next = append(next, d+"/"+e.name)
				}
			}
		}
		dirs = next
	}
	return unitsOf(agent, len(dirs), func(i int) []string {
		files := []string{dirs[i] + "/" + main}
		for _, f := range also {
			files = append(files, dirs[i]+"/"+f)
		}
		return files
	})
}

// n 个会话，files 给出第 i 个由哪些文件组成；第一个文件不存在的跳过
func unitsOf(agent string, n int, files func(i int) []string) (out []unit) {
	all, ok := make([]unit, n), make([]bool, n)
	parallel(n, func(i int) {
		f := files(i)
		all[i], ok[i] = unitOf(agent, f[0], f[1:]...)
	})
	for i, u := range all {
		if ok[i] {
			out = append(out, u)
		}
	}
	return
}

func dbUnit(agent, file string) (out []unit) {
	if u, ok := unitOf(agent, file, file+"-wal"); ok {
		out = append(out, u)
	}
	return
}

// 对话记录一般在 brain 里；个别会话没有，只能读原始数据库
func listAgy() []unit {
	root, logged := agyDir(), map[string]bool{}
	ids := namesIn(root + "/brain")
	out := unitsOf("agy", len(ids), func(i int) []string {
		return []string{root + "/brain/" + ids[i] + "/.system_generated/logs/transcript.jsonl"}
	})
	for _, u := range out {
		logged[agyID(u.file)] = true
	}
	dbs := map[string]entry{}
	for _, e := range readDir(root + "/conversations") {
		dbs[e.name] = e
	}
	for name, e := range dbs {
		if id, ok := strings.CutSuffix(name, ".db"); ok && !logged[id] {
			wal := dbs[name+"-wal"]
			out = append(out, unit{"agy", root + "/conversations/" + name, stampOf(e.mtime, e.size, wal.mtime, wal.size)})
		}
	}
	return out
}

func agyID(file string) string {
	rest := strings.TrimPrefix(file, agyDir()+"/")
	return strings.TrimSuffix(strings.Split(rest, "/")[1], ".db")
}

// 新版一个会话一个目录，旧版是 <id>.jsonl 加同名目录里的 workspace.yaml
func listCopilot() []unit {
	root := copilotDir()
	out := inDirs("copilot", root, 1, "events.jsonl", "workspace.yaml", ".detached")
	for _, e := range readDir(root) {
		if id, ok := strings.CutSuffix(e.name, ".jsonl"); ok && !e.dir {
			if u, ok := unitOf("copilot", root+"/"+e.name, root+"/"+id+"/workspace.yaml"); ok {
				out = append(out, u)
			}
		}
	}
	return out
}

func copilotDir() string { return envPath("COPILOT_HOME", home+"/.copilot") + "/session-state" }

func listVSCode() (out []unit) {
	user := home + "/.config/Code/User"
	if runtime.GOOS == "darwin" {
		user = home + "/Library/Application Support/Code/User"
	}
	dirs := []string{user + "/globalStorage/emptyWindowChatSessions"}
	for _, e := range readDir(user + "/workspaceStorage") {
		dirs = append(dirs, user+"/workspaceStorage/"+e.name+"/chatSessions")
	}
	lists := make([][]entry, len(dirs))
	parallel(len(dirs), func(i int) { lists[i] = readDir(dirs[i]) })
	for i, list := range lists {
		logs := map[string]bool{} // 1.109 起写 jsonl，旧的 json 还留在原地
		for _, e := range list {
			logs[e.name] = true
		}
		for _, e := range list {
			id, old := strings.CutSuffix(e.name, ".json")
			if old && !logs[id+".jsonl"] || strings.HasSuffix(e.name, ".jsonl") {
				out = append(out, unit{"copilot-vscode", dirs[i] + "/" + e.name, stampOf(e.mtime, e.size)})
			}
		}
	}
	return
}

// 有数据库就用数据库；1.2 以前每个会话、每条消息各是一个 json
func listOpenCode() []unit {
	root := dataDir() + "/opencode"
	if db := dbUnit("opencode", root+"/opencode.db"); db != nil {
		return db
	}
	var files []string
	for _, project := range readDir(root + "/storage/session") {
		for _, e := range readDir(root + "/storage/session/" + project.name) {
			if strings.HasPrefix(e.name, "ses_") && strings.HasSuffix(e.name, ".json") {
				files = append(files, root+"/storage/session/"+project.name+"/"+e.name)
			}
		}
	}
	return unitsOf("opencode", len(files), func(i int) []string { // 来了新消息，消息目录的时间会变
		return []string{files[i], root + "/storage/message/" + strings.TrimSuffix(filepath.Base(files[i]), ".json")}
	})
}

type crushProject struct {
	Path string
	Data string `json:"data_dir"`
}

func crushProjects() []crushProject {
	var all struct{ Projects []crushProject }
	readJSON(envPath("CRUSH_GLOBAL_DATA", dataDir()+"/crush")+"/projects.json", &all)
	return all.Projects
}

func listCrush() (out []unit) {
	seen := map[string]bool{}
	for _, p := range crushProjects() {
		if p.Data != "" && !seen[p.Data] {
			seen[p.Data] = true
			out = append(out, dbUnit("crush", p.Data+"/crush.db")...)
		}
	}
	return
}

func vibeDir() string { return envPath("VIBE_HOME", home+"/.vibe") + "/logs/session" }

func listVibe() (out []unit) {
	for _, u := range inDirs("vibe", vibeDir(), 1, "meta.json", "messages.jsonl") {
		if strings.HasPrefix(u.file, vibeDir()+"/session_") {
			out = append(out, u)
		}
	}
	for _, e := range readDir(vibeDir() + "/unified") {
		dir := vibeDir() + "/unified/" + e.name
		if !e.dir || e.name[0] == '.' {
			continue
		}
		files := []string{} // 平时的对话只追加到 journal
		for _, j := range readDir(dir + "/journal") {
			files = append(files, dir+"/journal/"+j.name)
		}
		if u, ok := unitOf("vibe", dir+"/CURRENT", files...); ok {
			out = append(out, u)
		}
	}
	return
}

type side struct {
	cwd, title string
	hidden     bool
}

// codex、agy 的标题，agy、kimi 的目录，都存在各自的旁路文件里
func sideInfo() map[string]side {
	info := map[string]side{}
	each := func(file string, use func(r map[string]any)) {
		b, _ := os.ReadFile(file)
		for line := range bytes.Lines(b) {
			var r map[string]any
			if json.Unmarshal(line, &r) == nil {
				use(r)
			}
		}
	}
	str := func(v any) string { s, _ := v.(string); return s }
	each(codexDir()+"/session_index.jsonl", func(r map[string]any) { info[str(r["id"])] = side{title: str(r["thread_name"])} })
	each(kimiDir()+"/session_index.jsonl", func(r map[string]any) {
		if id := str(r["sessionId"]); id != "" {
			info[id] = side{cwd: str(r["workDir"])}
		}
	})
	each(agyDir()+"/history.jsonl", func(r map[string]any) {
		if id := str(r["conversationId"]); id != "" {
			info[id] = side{cwd: str(r["workspace"])}
		}
	})

	// 没装 agy，或库正被重写时，退回 history.jsonl
	rows, err := rowsIn(agyDir()+"/conversation_summaries.db", "SELECT conversation_id id, title, workspace_uris uris, nesting_depth depth FROM conversation_summaries")
	if err != nil {
		return info
	}
	for _, r := range rows {
		cwd := info[r.str("id")].cwd
		var list []string
		if json.Unmarshal([]byte(r.str("uris")), &list); cwd == "" && len(list) > 0 {
			cwd = pathOf(list[0])
		}
		info[r.str("id")] = side{cwd, r.str("title"), r.num("depth") > 0}
	}
	return info
}

// file:///a/b → /a/b；别的网址返回空
func pathOf(uri string) string {
	if u, err := url.Parse(uri); err == nil && u.Scheme == "file" {
		return u.Path
	}
	return ""
}

func readJSON(file string, v any) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
