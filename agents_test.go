package main

import (
	"database/sql"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func put(t *testing.T, file, text string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(home+"/"+file), 0o700)
	if err := os.WriteFile(home+"/"+file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func putDB(t *testing.T, file, script string, args ...any) {
	t.Helper()
	os.MkdirAll(filepath.Dir(home+"/"+file), 0o700)
	db, err := sql.Open("sqlite", home+"/"+file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(script, args...); err != nil {
		t.Fatal(err)
	}
}

// 空的 HOME，并去掉会改变会话位置的环境变量
func emptyHome(t *testing.T) {
	old := home
	home = t.TempDir()
	t.Cleanup(func() { home = old })
	for _, k := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "COPILOT_HOME", "FX_HOME", "GROK_HOME", "HERMES_HOME", "KIMI_CODE_HOME",
		"XDG_DATA_HOME", "CRUSH_GLOBAL_DATA", "VIBE_HOME", "PI_CODING_AGENT_SESSION_DIR", "PI_CODING_AGENT_DIR"} {
		t.Setenv(k, "")
	}
}

type found struct {
	id, cwd, title, prompts, replies, command string
	t                                         int64
}

// 列出、展开、解析一种 agent 的所有会话，隐藏的不要
func readAll(t *testing.T, name string) (out []found) {
	t.Helper()
	a := agents[slices.IndexFunc(agents, func(a *agent) bool { return a.name == name })]
	units := a.list()
	if a.expand != nil {
		var all []unit
		for _, u := range units {
			if strings.HasSuffix(u.file, ".json") {
				all = append(all, u)
				continue
			}
			more, err := a.expand(u.file)
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, more...)
		}
		units = all
	}
	side := sideInfo()
	for _, u := range units {
		p, err := a.parse(u.file)
		if err != nil {
			t.Fatalf("%s：%v", u.file, err)
		}
		if p.hidden || side[p.id].hidden || len(p.prompts) == 0 {
			continue
		}
		s := &session{file: u.file, id: p.id, agent: name, cwd: first(p.cwd, side[p.id].cwd), yolo: p.yolo}
		out = append(out, found{s.id, s.cwd, first(p.named, p.title), strings.Join(p.prompts, "|"), strings.Join(p.replies, "|"), strings.Join(a.command(s), " "), p.t})
	}
	slices.SortFunc(out, func(a, b found) int { return strings.Compare(a.id, b.id) })
	return
}

func Test各家的会话(t *testing.T) {
	const at = 1784110807000
	for _, c := range []struct {
		name  string
		files func(t *testing.T)
		want  []found
	}{
		{"cursor", func(t *testing.T) {
			ws := "72a5b5cf2ec4ab6af9e30c4e6b6b1f3e" // 对不上任何目录
			for _, id := range []string{"c1", "sub"} {
				meta := `{"agentId":"` + id + `","name":"New Agent","isRunEverything":true,"createdAt":1784110800000`
				if id == "sub" {
					meta += `,"subagentInfo":{"x":1}`
				}
				putDB(t, ".cursor/chats/"+ws+"/"+id+"/store.db", `CREATE TABLE meta(key TEXT, value TEXT); CREATE TABLE blobs(id TEXT, data BLOB);
					INSERT INTO meta VALUES('0', hex(?1));
					INSERT INTO blobs VALUES
						('a', '{"role":"system","content":"系统提示"}'),
						('b', '{"role":"user","content":"<user_info>\nWorkspace Path: /别处\n</user_info>\n<rules>规则</rules>"}'),
						('c', x'0a0301'),
						('d', '{"role":"user","content":[{"type":"text","text":"<timestamp>周一</timestamp>\n<user_query>\n修登录\n</user_query>"}]}'),
						('e', '{"role":"assistant","content":[{"type":"reasoning","text":"想法"},{"type":"text","text":"好了"}]}'),
						('f', '{"role":"tool","content":[{"type":"tool-result","result":"输出"}]}')`, meta+"}")
			}
			put(t, ".cursor/chats/"+ws+"/c1/meta.json", `{"title":"登录","cwd":"/work/cur","updatedAtMs":1784110807000}`)
		}, []found{{"c1", "/work/cur", "登录", "修登录", "好了", "cursor-agent --resume c1 --yolo", at}}},

		{"grok", func(t *testing.T) {
			dir := ".grok/sessions/%2Fwork%2Fgrok/"
			put(t, dir+"g1/summary.json", `{"info":{"id":"g1"},"generated_title":"标题","updated_at":"2026-07-15T10:20:00Z"}`)
			say := func(kind, text, meta, id string) string {
				return `{"timestamp":1784110807,"params":{"_meta":{"promptId":"` + id + `"},"update":{"sessionUpdate":"` + kind + `","content":{"type":"text","text":"` + text + `"},"_meta":{` + meta + `}}}}` + "\n"
			}
			put(t, dir+"g1/updates.jsonl", say("user_message_chunk", "第一", `"promptIndex":0`, "")+say("user_message_chunk", "句", `"promptIndex":0`, "")+
				say("agent_message_chunk", "回", "", "p1")+say("agent_message_chunk", "复", "", "p1")+
				say("user_message_chunk", "补发", `"promptIndex":1,"hideFromScrollback":true`, "")+
				say("user_message_chunk", "撤回的", `"promptIndex":1`, "")+`{"params":{"update":{"sessionUpdate":"rewind_marker","target_prompt_index":1}}}`+"\n"+
				say("user_message_chunk", "重说", `"promptIndex":1`, "")+`{"params":{"upd`)
			put(t, dir+"g2/summary.json", `{"info":{"id":"g2"},"session_kind":"subagent"}`)
			put(t, dir+"g2/updates.jsonl", say("user_message_chunk", "子任务", `"promptIndex":0`, ""))
		}, []found{{"g1", "/work/grok", "标题", "第一句|重说", "回复", "grok --resume g1", 1784110807000}}},

		{"copilot", func(t *testing.T) {
			dir := ".copilot/session-state/"
			log := func(id, more string) string {
				return `{"type":"session.start","data":{"sessionId":"` + id + `"` + more + `,"context":{"cwd":"/work/cp"}}}
{"type":"user.message","timestamp":"2026-07-15T10:20:07Z","data":{"content":"加测试"}}
{"type":"assistant.message","agentId":"sub","data":{"content":"子 agent 说的"}}
{"type":"assistant.message","data":{"content":"加好了"}}
`
			}
			put(t, dir+"p1/events.jsonl", log("p1", ""))
			put(t, dir+"p1/workspace.yaml", "id: p1\nname: 'It''s 测试'\nsummary: 旧名\n")
			put(t, dir+"p2.jsonl", log("p2", ""))
			put(t, dir+"p2/workspace.yaml", "name: |\n  多行\n")
			put(t, dir+"p3/events.jsonl", log("p3", `,"detachedFromSpawningParentSessionId":"p1"`))
			put(t, dir+"p4/events.jsonl", log("p4", ""))
			put(t, dir+"p4/.detached", "")
		}, []found{{"p1", "/work/cp", "It's 测试", "加测试", "加好了", "copilot --resume p1", at}, {"p2", "/work/cp", "", "加测试", "加好了", "copilot --resume p2", at}}},

		{"copilot-vscode", func(t *testing.T) {
			dir := ".config/Code/User/workspaceStorage/w/"
			if runtime.GOOS == "darwin" {
				dir = "Library/Application Support/Code/User/workspaceStorage/w/"
			}
			put(t, dir+"workspace.json", `{"folder":"file:///work/vs%20code"}`)
			put(t, dir+"chatSessions/v1.json", `{"sessionId":"v1","requests":[{"message":{"text":"被日志取代的旧文件"}}]}`)
			put(t, dir+"chatSessions/v1.jsonl", `{"kind":0,"v":{"sessionId":"v1","requests":[]}}
{"kind":2,"k":["requests"],"v":[{"timestamp":1784110807000,"message":{"text":"问"},"response":[{"value":"半"}]}]}
{"kind":2,"k":["requests",0,"response"],"i":0,"v":[{"value":"看 "},{"kind":"inlineReference"},{"value":"这里"},{"kind":"thinking","value":"想法"}]}
{"kind":1,"k":["customTitle"],"v":"改名"}
{"kind":2,"k":["requ`)
			put(t, dir+"chatSessions/v2.json", `{"sessionId":"v2","requests":[]}`)
		}, []found{{"v1", "/work/vs code", "改名", "问", "看 这里", "code /work/vs code", at}}},

		{"opencode", func(t *testing.T) { // 正在从 1.x 搬：o1 还没搬，o9 搬过又删了
			putDB(t, ".local/share/opencode/opencode.db", `
				CREATE TABLE session(id TEXT, parent_id TEXT, title TEXT, directory TEXT, time_created INT, time_updated INT);
				CREATE TABLE message(id TEXT, session_id TEXT, time_created INT, time_updated INT, data TEXT);
				CREATE TABLE part(id TEXT, message_id TEXT, session_id TEXT, time_created INT, time_updated INT, data TEXT);
				CREATE TABLE session_v2(id TEXT, parent_id TEXT, title TEXT, directory TEXT, time_created INT, time_updated INT);
				CREATE TABLE session_message(id TEXT, session_id TEXT, type TEXT, seq INT, time_created INT, time_updated INT, data TEXT);
				CREATE TABLE kv(key TEXT, value TEXT);
				INSERT INTO kv VALUES('migration.v1-v2', '{"phase":"sessions","cursor":"o5"}');
				INSERT INTO session VALUES('o1', NULL, '旧', '/work/oc', 1, 1784110807000), ('o9', NULL, '删掉的', '/', 1, 2), ('o0', 'o1', '子会话', '/', 1, 2);
				INSERT INTO message VALUES('m1', 'o1', 1, 1, '{"role":"user"}'), ('m2', 'o1', 2, 2, '{"role":"assistant"}');
				INSERT INTO part VALUES('p1', 'm1', 'o1', 1, 1, '{"type":"text","text":"问"}'), ('p2', 'm1', 'o1', 2, 2, '{"type":"text","text":"文件内容","synthetic":true}'),
					('p3', 'm2', 'o1', 3, 3, '{"type":"tool","text":"输出"}'), ('p4', 'm2', 'o1', 4, 4, '{"type":"text","text":"答"}');
				INSERT INTO session_v2 VALUES('o7', NULL, '新', '/work/oc', 1, 1784110807000), ('o8', 'o7', '子会话', '/', 1, 2);
				INSERT INTO session_message VALUES('m3', 'o7', 'user', 1, 1, 1, '{"text":"问二"}'), ('m4', 'o7', 'system', 2, 2, 2, '{"text":"系统"}'),
					('m5', 'o7', 'assistant', 3, 3, 3, '{"content":[{"type":"reasoning","text":"想法"},{"type":"text","text":"答二"}]}')`)
		}, []found{{"o1", "/work/oc", "旧", "问", "答", "opencode /work/oc --session o1", at}, {"o7", "/work/oc", "新", "问二", "答二", "opencode /work/oc --session o7", at}}},

		{"crush", func(t *testing.T) {
			put(t, ".local/share/crush/projects.json", `{"projects":[{"path":"/work/crush","data_dir":"`+home+`/p/.crush"},{"path":"/没了","data_dir":"/没了"}]}`)
			putDB(t, "p/.crush/crush.db", `
				CREATE TABLE sessions(id TEXT, parent_session_id TEXT, title TEXT, message_count INT, updated_at INT, created_at INT);
				CREATE TABLE messages(id TEXT, session_id TEXT, role TEXT, parts TEXT, created_at INT, updated_at INT);
				INSERT INTO sessions VALUES('r1', NULL, '标题', 2, 1784110807, 1), ('r2', 'r1', '子会话', 1, 1, 1);
				INSERT INTO messages VALUES('1', 'r1', 'user', '[{"type":"text","data":{"text":"问"}}]', 1, 1), ('3', 'r2', 'user', '[{"type":"text","data":{"text":"子任务"}}]', 1, 1),
					('2', 'r1', 'assistant', '[{"type":"tool_call","data":{"name":"bash"}},{"type":"text","data":{"text":"答"}}]', 2, 2)`)
		}, []found{{"r1", "/work/crush", "标题", "问", "答", "crush --session r1", at}}},

		{"kimi", func(t *testing.T) {
			put(t, ".kimi-code/session_index.jsonl", `{"sessionId":"k1","sessionDir":"/x/k1","workDir":"/work/kimi"}`)
			put(t, ".kimi-code/sessions/w/k1/state.json", `{"title":"标题","updatedAt":1784110807000}`)
			put(t, ".kimi-code/sessions/w/k1/agents/main/wire.jsonl", `{"type":"context.append_message","message":{"role":"user","content":"提醒","origin":{"kind":"injection"}}}
{"type":"context.append_message","message":{"role":"user","content":[{"type":"text","text":"问"}],"origin":{"kind":"user"}}}
{"type":"context.append_loop_event","event":{"type":"step.begin","uuid":"s1"}}
{"type":"context.append_loop_event","event":{"type":"content.part","stepUuid":"s1","part":{"type":"text","text":"答"}}}
{"type":"context.append_loop_event","event":{"type":"content.part","stepUuid":"s1","part":{"type":"think","think":"想法"}}}
{"type":"context.append_loop_event","event":{"type":"content.part","stepUuid":"s1","part":{"type":"text","text":"完"}}}
{"type":"context.append_message","message":{"role":"user","content":"撤回的","origin":{"kind":"user"}}}
{"type":"context.append_loop_event","event":{"type":"content.part","stepUuid":"s2","part":{"type":"text","text":"也撤回"}}}
{"type":"context.undo","count":1}
{"type":"context.append_message","message":{"role":"user","content":"很长的技能正文","origin":{"kind":"skill_activation","trigger":"user-slash","skillName":"review","skillArgs":"main"}}}
`)
			put(t, ".kimi-code/sessions/w/k2/session-meta/state.json", `{"cwd":"/work/old","customTitle":"旧版","lastPrompt":"只有这句","updatedAt":"2026-07-15T10:20:07Z"}`)
		}, []found{{"k1", "/work/kimi", "标题", "问|/review main", "答完", "kimi --session k1", at}, {"k2", "/work/old", "旧版", "只有这句", "", "kimi --session k2", at}}},

		{"hermes", func(t *testing.T) { // h1 压缩后接着聊成了 h2
			putDB(t, ".hermes/state.db", `
				CREATE TABLE sessions(id TEXT, source TEXT, model_config TEXT, parent_session_id TEXT, started_at REAL, ended_at REAL, end_reason TEXT, title TEXT, cwd TEXT, git_repo_root TEXT, last_activity_at REAL, hidden INT DEFAULT 0);
				CREATE TABLE messages(id INTEGER PRIMARY KEY, session_id TEXT, role TEXT, content TEXT, timestamp REAL, active INT DEFAULT 1, compacted INT DEFAULT 0, display_kind TEXT, _compressed_summary INT DEFAULT 0, message_uid TEXT);
				INSERT INTO sessions VALUES('h1', 'cli', NULL, NULL, 1, 5, 'compression', '标题', '', '', 1, 0), ('h2', 'cli', NULL, 'h1', 6, NULL, NULL, NULL, '', '/work/hm', 1784110807, 0),
					('h3', 'cron', NULL, NULL, 1, 1, '', '定时', '/', '', 1, 0), ('h4', 'cli', '{"_delegate_from":"h2"}', 'h2', 1, 1, '', '', '/', '', 1, 0), ('h5', 'cli', NULL, NULL, 1, 1, '', '', '/', '', 1, 1);
				INSERT INTO messages(session_id, role, content, timestamp, active, compacted, display_kind, _compressed_summary, message_uid) VALUES
					('h1', 'user', '问', 1, 0, 1, NULL, 0, 'u1'), ('h1', 'user', '撤回的', 2, 0, 0, NULL, 0, NULL), ('h1', 'assistant', '摘要', 3, 1, 0, NULL, 1, NULL),
					('h2', 'user', '问', 6, 1, 0, NULL, 0, 'u1'), ('h2', 'user', '[IMPORTANT: 后台任务完成]', 7, 1, 0, NULL, 0, NULL), ('h2', 'tool', '输出', 7, 1, 0, NULL, 0, NULL),
					('h2', 'user', '[OUT-OF-BAND USER MESSAGE — x]
插一句
[/OUT-OF-BAND USER MESSAGE]', 8, 1, 0, 'steer', 0, 'u2'), ('h2', 'assistant', '答', 9, 1, 0, NULL, 0, NULL), ('h2', 'assistant', '内部', 9, 1, 0, 'hidden', 0, NULL),
					('h3', 'user', '定时任务', 1, 1, 0, NULL, 0, NULL), ('h4', 'user', '子任务', 1, 1, 0, NULL, 0, NULL), ('h5', 'user', '隐藏', 1, 1, 0, NULL, 0, NULL)`)
		}, []found{{"h2", "/work/hm", "标题", "问|插一句", "答", "hermes --resume h2", at}}},

		{"vibe", func(t *testing.T) {
			dir := ".vibe/logs/session/"
			put(t, dir+"session_1/meta.json", `{"session_id":"b1","title":"旧版","end_time":"2026-07-15T10:20:07Z","environment":{"working_directory":"/work/vibe"},"auto_approve":false}`)
			put(t, dir+"session_1/messages.jsonl", `{"role":"user","content":"问"}`+"\n"+`{"role":"tool","content":"输出"}`+"\n"+`{"role":"assistant","content":"答"}`)
			for id, kind := range map[string]string{"b2": "root", "b3": "subagent"} {
				u := dir + "unified/" + id + "/"
				put(t, u+"CURRENT", `{"session_id":"`+id+`","generation":"3"}`)
				put(t, u+"generations/3/manifest.json", `{"runtime_state":{"path":"r.json"},"projection_state":{"path":"p.json","chunks":["aa"]},"recovery_journal_segment":{"path":"journal/4.jsonl"}}`)
				put(t, u+"generations/3/r.json", `{"storage_lifetime":"persistent","session_metadata":{"cwd":"/work/vibe","agent_name":"auto-approve"},"identity":{"kind":"`+kind+`"}}`)
				put(t, u+"generations/3/p.json", `{"snapshot":{"session":{"title":null,"createdAt":1},"history":{"entries":[]}}}`)
				put(t, u+"chunks/aa.json", `[{"type":"message","id":"u1","role":"user","content":[{"type":"text","text":"问"}]},{"type":"reasoning","id":"r1","text":"想法"},{"type":"message","id":"a1","role":"assistant","content":[{"type":"text","text":"草稿"}]}]`)
				put(t, u+"journal/4.jsonl", `{"type":"projection_delta","payload":{"delta":[{"op":"replace_entry","id":"a1","entry":{"type":"message","id":"a1","role":"assistant","content":[{"type":"text","text":"定稿"}]}},{"op":"append_entry","entry":{"type":"message","id":"x","role":"user","content":[{"type":"text","text":"删掉"}]}},{"op":"remove_entry","id":"x"},{"op":"set_envelope","state":{"session":{"title":"新版","updatedAt":1784110807000}}}]}}
{"type":"projection_delta","payload":{"delta":[{"op":"app`)
			}
		}, []found{{"b1", "/work/vibe", "旧版", "问", "答", "vibe --resume b1", at}, {"b2", "/work/vibe", "新版", "问", "定稿", "vibe --resume b2 --agent auto-approve", at}}},

		{"fx", func(t *testing.T) {
			for id, child := range map[string]string{"-x1": "false", "-x2": "true"} {
				put(t, ".fx/sessions/"+id+"/session.json", `{"id":"`+id+`","workspace_root":"/work/fx","updated_at_ms":1784110807000,"title":"标题","subagent_child":`+child+`}`)
				put(t, ".fx/sessions/"+id+"/events.jsonl", `{"event":{"user":{"text":"问"}}}
{"event":{"tool_result":{"preview":"输出"}}}
{"event":{"assistant":{"text":"答"}}}
{"event":{"steering":{"text":"插一句"}}}
{"event":{"interrupted":{"partial_text":"没说完"}}}
`)
			}
		}, []found{{"-x1", "/work/fx", "标题", "问|插一句", "答|没说完", "fx resume --id -x1", at}}},

		{"agy", func(t *testing.T) { // y1 的记录里没有提问，要去数据库里读
			field := func(n uint64, b []byte) []byte {
				return append(binary.AppendUvarint(binary.AppendUvarint(nil, n<<3|2), uint64(len(b))), b...)
			}
			step := func(kind uint64, text []byte) []byte {
				when := field(5, field(1, append([]byte{8}, binary.AppendUvarint(nil, 1784110807)...)))
				return append(append(append([]byte{8}, binary.AppendUvarint(nil, kind)...), when...), text...)
			}
			putDB(t, ".gemini/antigravity-cli/conversations/y1.db", `CREATE TABLE trajectory_metadata_blob(id TEXT, data BLOB); INSERT INTO trajectory_metadata_blob VALUES('main', ?1);
				CREATE TABLE steps(idx INT, step_type INT, status INT, step_payload BLOB); INSERT INTO steps VALUES(0, 14, 3, ?2), (1, 15, 3, ?3), (2, 8, 3, ?2);`,
				field(1, field(1, []byte("file:///work/agy"))), step(14, field(19, field(2, []byte("<USER_REQUEST>问</USER_REQUEST>")))), step(15, field(20, field(1, []byte("答")))))
			os.Link(home+"/.gemini/antigravity-cli/conversations/y1.db", home+"/.gemini/antigravity-cli/conversations/y0.db")
			put(t, ".gemini/antigravity-cli/brain/y2/.system_generated/logs/transcript.jsonl", `{"type":"USER_INPUT","content":"有记录的","created_at":"2026-07-15T10:20:07Z"}`)
			put(t, ".gemini/antigravity-cli/conversations/y2.db", "不会去读")
			put(t, ".gemini/antigravity-cli/brain/y1/.system_generated/logs/transcript.jsonl", `{"type":"USER_INPUT","content":""}`)
			put(t, ".gemini/antigravity-cli/history.jsonl", `{"conversationId":"y2","workspace":"/work/two"}`)
		}, []found{{"y0", "/work/agy", "", "问", "答", "agy --conversation y0", at}, {"y1", "/work/agy", "", "问", "答", "agy --conversation y1", at}, {"y2", "/work/two", "", "有记录的", "", "agy --conversation y2", at}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			emptyHome(t)
			for _, a := range agents { // 一个都没装时
				if got := a.list(); len(got) > 0 {
					t.Fatalf("空的 HOME 里 %s 列出了 %v", a.name, got)
				}
			}
			c.files(t)
			if got := readAll(t, c.name); !slices.Equal(got, c.want) {
				t.Fatalf("得到\n%+v\n应为\n%+v", got, c.want)
			}
		})
	}
}

func Test旧版OpenCode(t *testing.T) {
	emptyHome(t)
	dir := ".local/share/opencode/storage/"
	put(t, dir+"session/p/ses_1.json", `{"id":"ses_1","title":"标题","directory":"/work/oc","time":{"updated":5}}`)
	put(t, dir+"session/p/ses_2.json", `{"id":"ses_2","parentID":"ses_1","title":"子会话"}`)
	put(t, dir+"message/ses_1/msg_1.json", `{"id":"msg_1","role":"user"}`)
	put(t, dir+"part/msg_1/prt_1.json", `{"type":"text","text":"问"}`)
	want := []found{{"ses_1", "/work/oc", "标题", "问", "", "opencode /work/oc --session ses_1", 5}}
	if got := readAll(t, "opencode"); !slices.Equal(got, want) {
		t.Fatalf("%+v", got)
	}
}

// 读别人的数据库时，旁边不能多出文件；还没并回主文件的内容要读得到
func Test只读打开数据库(t *testing.T) {
	emptyHome(t)
	file := home + "/a.db"
	db, _ := sql.Open("sqlite", file)
	if _, err := db.Exec("PRAGMA journal_mode=WAL; CREATE TABLE t(a); INSERT INTO t VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	if rows, err := rowsIn(file, "SELECT a FROM t"); err != nil || len(rows) != 1 {
		t.Fatal("正在使用时读不到", rows, err)
	}
	db.Close() // 关掉后 -wal 和 -shm 都没了
	before := len(readDir(home))
	if rows, err := rowsIn(file, "SELECT a FROM t"); err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	if n := len(readDir(home)); n != before || n != 1 {
		t.Fatalf("多出了文件：%v", readDir(home))
	}
	if _, err := rowsIn(home+"/没有.db", "SELECT 1"); err == nil || len(readDir(home)) != 1 {
		t.Fatal("不存在的库要报错，也不能新建")
	}
}
