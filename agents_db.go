package main

import (
	"crypto/md5"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
)

// 会话存在 SQLite 里的几家

type row map[string]any

func (r row) str(k string) string {
	switch v := r[k].(type) {
	case string:
		return v
	case []byte:
		return string(v)
	}
	return ""
}

func (r row) num(k string) float64 {
	switch v := r[k].(type) {
	case int64:
		return float64(v)
	case float64:
		return v
	}
	return 0
}

// 只读打开，并且不在别人的数据库旁边留下文件：普通只读方式遇到 WAL 模式的库会新建 -shm。
// 有没并回去的 -wal 时 -shm 一般已经在了；没有时当作不会变的文件来读
func openDB(file string) (*sql.DB, error) {
	mode := "mode=ro&_pragma=busy_timeout(500)"
	wal, err1 := os.Stat(file + "-wal")
	if _, err2 := os.Stat(file + "-shm"); err1 != nil || err2 != nil || wal.Size() == 0 {
		mode = "mode=ro&immutable=1"
	}
	if _, err := os.Stat(file); err != nil {
		return nil, err
	}
	return sql.Open("sqlite", (&url.URL{Scheme: "file", Path: file, RawQuery: mode}).String())
}

func rowsIn(file, q string, args ...any) ([]row, error) {
	db, err := openDB(file)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return rowsOf(db, q, args...)
}

func rowsOf(db *sql.DB, q string, args ...any) (out []row, err error) {
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		vals, at := make([]any, len(names)), make([]any, len(names))
		for i := range vals {
			at[i] = &vals[i]
		}
		if err := rows.Scan(at...); err != nil {
			return nil, err
		}
		r := row{}
		for i, n := range names {
			r[n] = vals[i]
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// 表里真有的那几列；版本不同，列也不同
func columns(db *sql.DB, table string, want ...string) ([]string, error) {
	rows, err := rowsOf(db, "SELECT name FROM pragma_table_info(?)", table)
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, r := range rows {
		have[r.str("name")] = true
	}
	return slices.DeleteFunc(want, func(c string) bool { return !have[c] }), nil
}

// 打开「数据库#会话 id」
func openSession(file string) (db *sql.DB, dbFile, id string, err error) {
	at := strings.LastIndex(file, "#")
	if at < 0 {
		return nil, "", "", fmt.Errorf("缺少会话 id")
	}
	db, err = openDB(file[:at])
	return db, file[:at], file[at+1:], err
}

// cursor：每个会话一个库，meta 表是会话信息，blobs 表是消息
func parseCursor(file string) (*parsed, error) {
	db, err := openDB(file)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	dir := filepath.Dir(file)
	s := &parsed{id: filepath.Base(dir)}
	var info struct {
		Name, Title, Cwd, ApprovalMode string
		CreatedAt, UpdatedAtMs         json.Number
		IsRunEverything                bool
		SubagentInfo                   any
	}
	if b, err := os.ReadFile(dir + "/meta.json"); err == nil {
		decode(b, &info)
	}
	s.title = info.Title
	metas, err := rowsOf(db, "SELECT value FROM meta")
	if err != nil {
		return nil, err
	}
	for _, m := range metas {
		b := []byte(m.str("value"))
		if raw, err := hex.DecodeString(string(b)); err == nil {
			b = raw
		}
		decode(b, &info)
	}
	if info.Name != "New Agent" { // 没起名时都叫这个
		s.title = first(s.title, info.Name)
	}
	s.cwd, s.hidden = info.Cwd, info.SubagentInfo != nil
	s.yolo = info.IsRunEverything || slices.Contains([]string{"unrestricted", "runEverything", "yolo"}, info.ApprovalMode)
	for _, n := range []json.Number{info.CreatedAt, info.UpdatedAtMs} {
		if t, err := n.Float64(); err == nil {
			s.t = max(s.t, millis(t))
		}
	}

	blobs, err := rowsOf(db, "SELECT data FROM blobs ORDER BY rowid")
	if err != nil {
		return nil, err
	}
	type message struct{ role, text string }
	var all []message
	queried := false
	for _, r := range blobs {
		var m struct {
			Role    string
			Content json.RawMessage
		}
		if b := []byte(r.str("data")); len(b) == 0 || b[0] != '{' || !decode(b, &m) {
			continue
		}
		if m.Role == "assistant" {
			s.parts(m.Content, "cursor")
		}
		if m.Role == "user" || m.Role == "assistant" {
			text := textOf(m.Content)
			queried = queried || m.Role == "user" && strings.Contains(text, "<user_query>")
			all = append(all, message{m.Role, text})
		}
	}
	if len(all) == 0 { // 旧版的消息不是 JSON
		for _, r := range blobs {
			if m := cursorPlain.FindStringSubmatch(r.str("data")); m != nil {
				all = append(all, message{"user", strings.Trim(m[1], "\x00\n\r\t\x12 ")})
			}
		}
	}
	workspace := filepath.Base(filepath.Dir(dir)) // 工作目录的 md5
	for _, m := range all {
		if m.role == "user" {
			if d := cursorWorkspace.FindStringSubmatch(m.text); s.cwd == "" && d != nil && fmt.Sprintf("%x", md5.Sum([]byte(d[1]))) == workspace {
				s.cwd = d[1]
			}
			if queried { // 真人的话在 <user_query> 里，别的都是自动附上的规则、环境
				var typed []string
				for _, q := range cursorQuery.FindAllStringSubmatch(m.text, -1) {
					typed = append(typed, q[1])
				}
				m.text = strings.Join(typed, "\n\n")
			} else {
				m.text = cursorContext.ReplaceAllString(m.text, "")
			}
		}
		s.say(m.role, m.text, 0)
	}
	if s.cwd == "" {
		s.cwd = first(cursorProjects()[workspace], fromEncoded(workspace))
	}
	return s, s.untimed(file)
}

var (
	cursorPlain     = regexp.MustCompile(`(?s)^(.*\S.*)\$[0-9a-f]{8}-[0-9a-f-]{27}\s*$`)
	cursorQuery     = regexp.MustCompile(`(?s)<user_query>\s*(.*?)\s*</user_query>`)
	cursorContext   = regexp.MustCompile(`(?s)<user_info>.*?</user_info>|<timestamp>.*?</timestamp>`)
	cursorWorkspace = regexp.MustCompile(`(?m)^\s*Workspace Path:\s*(/.*?)\s*$`)
	cursorLogged    = regexp.MustCompile(`(?m)workspacePath=(/.*?)\s*$`)
)

// 旧会话只记了目录的 md5，从各项目的日志里找回原路径
var cursorProjects = sync.OnceValue(func() map[string]string {
	found := map[string]string{}
	for _, p := range readDir(home + "/.cursor/projects") {
		b, _ := os.ReadFile(home + "/.cursor/projects/" + p.name + "/worker.log")
		for _, m := range cursorLogged.FindAllSubmatch(b, -1) {
			found[fmt.Sprintf("%x", md5.Sum(m[1]))] = string(m[1])
		}
	}
	return found
})

// crush：每个项目一个库
func expandCrush(file string) (out []unit, err error) {
	rows, err := rowsIn(file, `SELECT s.id, s.updated_at at, s.message_count n, (SELECT max(updated_at) FROM messages WHERE session_id=s.id) last
		FROM sessions s WHERE s.message_count > 0 AND s.parent_session_id IS NULL`)
	for _, r := range rows {
		out = append(out, unit{"crush", file + "#" + r.str("id"), stampOf(int64(r.num("at")), int64(r.num("n")), int64(r.num("last")))})
	}
	return out, err
}

func parseCrush(file string) (*parsed, error) {
	db, dbFile, id, err := openSession(file)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	s := &parsed{id: id}
	for _, p := range crushProjects() {
		if p.Data+"/crush.db" == dbFile {
			s.cwd = p.Path
			break
		}
	}
	rows, err := rowsOf(db, "SELECT title, updated_at at FROM sessions WHERE id=?", id)
	if err != nil || len(rows) == 0 {
		return nil, errors.Join(err, errGone(rows))
	}
	s.title, s.t = rows[0].str("title"), millis(rows[0].num("at"))
	msgs, err := rowsOf(db, "SELECT role, parts, created_at at FROM messages WHERE session_id=? ORDER BY created_at, rowid", id)
	for _, m := range msgs {
		var parts []struct {
			Type string
			Data struct {
				Text, Name string
				Input      json.RawMessage
			}
		}
		decode([]byte(m.str("parts")), &parts)
		for _, p := range parts {
			if p.Type == "tool_call" && m.str("role") == "assistant" {
				s.call(p.Data.Name, p.Data.Input)
			}
			if p.Type == "text" {
				s.say(m.str("role"), p.Data.Text, millis(m.num("at")))
			}
		}
	}
	return s, err
}

func errGone(rows []row) error {
	if len(rows) == 0 {
		return errors.New("会话已不在数据库里")
	}
	return nil
}

// opencode 2 用 session_v2，1.x 用 session。从 1.x 升级时在后台从新到旧逐个搬，没搬完的还得从旧表读；
// 搬完之后删除会话只动新表，旧表里的就不能再看了
func expandOpenCode(file string) (out []unit, err error) {
	db, err := openDB(file)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	tables, err := rowsOf(db, "SELECT name FROM sqlite_master WHERE type='table' AND name IN ('session', 'session_v2', 'kv')")
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, t := range tables {
		have[t.str("name")] = true
	}
	add := func(q string, args ...any) error {
		rows, err := rowsOf(db, q, args...)
		for _, r := range rows {
			out = append(out, unit{"opencode", file + "#" + r.str("id"), stampOf(int64(r.num("at")), int64(r.num("n")), int64(r.num("last")))})
		}
		return err
	}
	if have["session_v2"] {
		if err := add(`SELECT s.id, s.time_updated at, count(m.id) n, max(m.time_updated) last
			FROM session_v2 s LEFT JOIN session_message m ON m.session_id=s.id WHERE s.parent_id IS NULL GROUP BY s.id`); err != nil {
			return nil, err
		}
	}
	if !have["session"] {
		return out, nil
	}
	from1 := `SELECT s.id, s.time_updated at, count(p.id) n, max(p.time_updated) last
		FROM session s LEFT JOIN part p ON p.session_id=s.id WHERE s.parent_id IS NULL %s GROUP BY s.id`
	if !have["session_v2"] {
		return out, add(fmt.Sprintf(from1, ""))
	}
	var moved struct{ Phase, Cursor string }
	if have["kv"] {
		state, err := rowsOf(db, "SELECT value FROM kv WHERE key='migration.v1-v2'")
		if err != nil {
			return nil, err
		}
		for _, r := range state {
			decode([]byte(r.str("value")), &moved)
		}
	}
	if moved.Phase == "completed" {
		return out, nil
	}
	if moved.Phase != "sessions" {
		moved.Cursor = ""
	}
	return out, add(fmt.Sprintf(from1, "AND (?1='' OR s.id < ?1) AND s.id NOT IN (SELECT id FROM session_v2)"), moved.Cursor)
}

func parseOpenCode(file string) (*parsed, error) {
	if strings.HasSuffix(file, ".json") {
		return parseOldOpenCode(file)
	}
	db, _, id, err := openSession(file)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	s := &parsed{id: id}
	info := "SELECT title, directory, max(time_created, coalesce(time_updated, 0)) at FROM %s WHERE id=?"
	rows, err := rowsOf(db, fmt.Sprintf(info, "session_v2"), id)
	v2 := err == nil && len(rows) > 0
	if !v2 {
		rows, err = rowsOf(db, fmt.Sprintf(info, "session"), id)
	}
	if err != nil || len(rows) == 0 {
		return nil, errors.Join(err, errGone(rows))
	}
	s.title, s.cwd, s.t = rows[0].str("title"), rows[0].str("directory"), int64(rows[0].num("at"))
	if v2 {
		rows, err = rowsOf(db, "SELECT type, data FROM session_message WHERE session_id=? AND type IN ('user', 'assistant') ORDER BY seq", id)
		for _, r := range rows {
			var d struct {
				Text    string
				Content json.RawMessage
			}
			decode([]byte(r.str("data")), &d)
			if r.str("type") == "assistant" {
				d.Text = textOf(d.Content)
			}
			s.say(r.str("type"), d.Text, 0)
		}
		return s, err
	}
	rows, err = rowsOf(db, `SELECT CASE WHEN json_extract(p.data,'$.type')='tool' THEN json_object('tool',json_extract(p.data,'$.tool'),'state',json_object('input',json_extract(p.data,'$.state.input'))) END tool,json_extract(m.data, '$.role') role, json_extract(p.data, '$.text') text, json_extract(p.data, '$.synthetic') auto
		FROM part p JOIN message m ON m.id=p.message_id WHERE p.session_id=? AND json_extract(p.data, '$.type') IN ('text','tool') ORDER BY m.time_created, m.id, p.time_created, p.id`, id)
	for _, r := range rows {
		if tool := r.str("tool"); tool != "" {
			var part toolPart
			if r.str("role") == "assistant" && json.Unmarshal([]byte(tool), &part) == nil {
				s.call(part.Tool, part.State.Input)
			}
			continue
		}
		if r.num("auto") == 0 { // 自动附上的文件内容、提醒
			s.say(r.str("role"), r.str("text"), 0)
		}
	}
	return s, err
}

// 1.2 以前：storage/session/<项目>/<会话>.json、message/<会话>/<消息>.json、part/<消息>/<段>.json
func parseOldOpenCode(file string) (*parsed, error) {
	var info struct {
		ID, Title, Directory, ParentID string
		Time                           struct{ Created, Updated int64 }
	}
	if err := readJSON(file, &info); err != nil {
		return nil, err
	}
	s := &parsed{id: info.ID, title: info.Title, cwd: info.Directory, t: max(info.Time.Created, info.Time.Updated), hidden: info.ParentID != ""}
	root := filepath.Dir(filepath.Dir(filepath.Dir(file)))
	sorted := func(dir string) []string { // 文件名里的 id 按时间递增
		var names []string
		for _, e := range readDir(dir) {
			if strings.HasSuffix(e.name, ".json") {
				names = append(names, dir+"/"+e.name)
			}
		}
		slices.Sort(names)
		return names
	}
	for _, f := range sorted(root + "/message/" + s.id) {
		var m struct{ ID, Role string }
		if err := readJSON(f, &m); err != nil {
			return nil, err
		}
		for _, f := range sorted(root + "/part/" + m.ID) {
			var p struct {
				Type, Text string
				Synthetic  bool
			}
			if err := readJSON(f, &p); err != nil {
				return nil, err
			}
			if p.Type == "text" && !p.Synthetic {
				s.say(m.Role, p.Text, 0)
			}
		}
	}
	return s, nil
}

// hermes：所有会话在一个库里。上下文压缩后会换一个新会话接着聊，要连成一个，用最后那个的 id 恢复

var hermesColumns = []string{"id", "source", "parent_session_id", "end_reason", "title", "display_name", "cwd", "git_repo_root",
	"started_at", "ended_at", "last_activity_at", "model_config", "hidden", "transcript_revision", "runtime_revision"}

func hermesSessions(db *sql.DB, where string, args ...any) ([]row, error) {
	cols, err := columns(db, "sessions", slices.Clone(hermesColumns)...)
	if err != nil {
		return nil, err
	}
	return rowsOf(db, "SELECT "+strings.Join(cols, ",")+" FROM sessions "+where, args...)
}

func hermesHidden(r row) bool {
	var c map[string]any
	json.Unmarshal([]byte(r.str("model_config")), &c)
	return r.num("hidden") != 0 || c["_delegate_from"] != nil ||
		slices.Contains([]string{"subagent", "cron", "webhook", "push", "kanban", "tool", "oneshot"}, r.str("source"))
}

// child 是不是 parent 压缩之后接着聊的
func hermesContinues(child, parent row) bool {
	var c map[string]any
	json.Unmarshal([]byte(child.str("model_config")), &c)
	return c["_branched_from"] == nil && c["_reset_from"] == nil && parent.str("end_reason") == "compression" &&
		parent.num("ended_at") > 0 && child.num("started_at") >= parent.num("ended_at") && !hermesHidden(parent)
}

// 还算数的消息：撤回的不算，压缩后收起来的算
func hermesActive(db *sql.DB) (string, error) {
	cols, err := columns(db, "messages", "active", "compacted")
	switch {
	case err != nil || !slices.Contains(cols, "active"):
		return "", err
	case slices.Contains(cols, "compacted"):
		return " AND (coalesce(active, 1)=1 OR coalesce(compacted, 0)=1)", nil
	}
	return " AND coalesce(active, 1)=1", nil
}

func expandHermes(file string) ([]unit, error) {
	db, err := openDB(file)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	sessions, err := hermesSessions(db, "")
	if err != nil {
		return nil, err
	}
	active, err := hermesActive(db)
	if err != nil {
		return nil, err
	}
	counts, err := rowsOf(db, "SELECT session_id id, max(id) last, count(*) n FROM messages WHERE 1"+active+" GROUP BY session_id")
	if err != nil {
		return nil, err
	}
	count, known, continued := map[string]row{}, map[string]row{}, map[string]bool{}
	for _, c := range counts {
		count[c.str("id")] = c
	}
	for _, s := range sessions {
		known[s.str("id")] = s
	}
	for _, s := range sessions {
		if p := known[s.str("parent_session_id")]; p != nil && !hermesHidden(s) && hermesContinues(s, p) {
			continued[p.str("id")] = true
		}
	}
	var out []unit
	for _, s := range sessions {
		if hermesHidden(s) || continued[s.str("id")] {
			continue
		}
		var n, last int64
		name := s
		for r, hops := s, 0; r != nil && hops < 100; hops++ { // 上限防止数据里有环
			c := count[r.str("id")]
			n, last = n+int64(c.num("n")), max(last, int64(c.num("last")))
			if name.str("title") == "" {
				name = r
			}
			if p := known[r.str("parent_session_id")]; p != nil && hermesContinues(r, p) {
				r = p
			} else {
				r = nil
			}
		}
		if n > 0 {
			sum := md5.Sum([]byte(name.str("title") + "\n" + s.str("display_name") + "\n" + s.str("cwd") + "\n" + s.str("git_repo_root")))
			out = append(out, unit{"hermes", file + "#" + s.str("id"), stampOf(n, last, int64(s.num("last_activity_at")*1000),
				int64(s.num("transcript_revision")), int64(s.num("runtime_revision")), int64(le.Uint64(sum[:])))})
		}
	}
	return out, nil
}

func parseHermes(file string) (*parsed, error) {
	db, _, id, err := openSession(file)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := hermesSessions(db, "WHERE id=?", id)
	if err != nil || len(rows) == 0 {
		return nil, errors.Join(err, errGone(rows))
	}
	tip := rows[0]
	chain := []row{tip} // 从新到旧
	for len(chain) < 100 {
		r := chain[len(chain)-1]
		older, err := hermesSessions(db, "WHERE id=?", r.str("parent_session_id"))
		if err != nil {
			return nil, err
		}
		if len(older) == 0 || !hermesContinues(r, older[0]) {
			break
		}
		chain = append(chain, older[0])
	}
	s := &parsed{id: id, hidden: hermesHidden(tip), cwd: first(strings.TrimSpace(tip.str("cwd")), strings.TrimSpace(tip.str("git_repo_root")))}
	for _, k := range []string{"started_at", "ended_at", "last_activity_at"} {
		s.t = max(s.t, millis(tip.num(k)))
	}
	for _, r := range chain {
		s.title = first(s.title, strings.TrimSpace(r.str("title")))
	}
	s.title = first(s.title, strings.TrimSpace(tip.str("display_name")))

	active, err := hermesActive(db)
	if err != nil {
		return nil, err
	}
	cols, err := columns(db, "messages", "role", "content", "timestamp", "display_kind", "_compressed_summary", "message_uid", "tool_calls")
	if err != nil {
		return nil, err
	}
	var all []row
	at := map[string]int{} // 压缩前后可能各留一份，位置按先出现的，内容按后面的
	slices.Reverse(chain)
	for _, r := range chain {
		msgs, err := rowsOf(db, "SELECT "+strings.Join(cols, ",")+" FROM messages WHERE session_id=? AND role IN ('user', 'assistant')"+active+" ORDER BY id", r.str("id"))
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			if kind := m.str("display_kind"); m.num("_compressed_summary") != 0 || kind != "" && kind != "steer" {
				continue
			}
			uid := m.str("message_uid")
			if i, ok := at[uid]; ok && uid != "" {
				all[i] = m
				continue
			}
			at[uid] = len(all)
			all = append(all, m)
		}
	}
	for _, m := range all {
		if m.str("role") == "assistant" {
			s.parts([]byte(m.str("tool_calls")), "openai")
		}
		text := strings.TrimSpace(m.str("content"))
		if v, ok := strings.CutPrefix(text, "\x00json:"); ok {
			text = textOf([]byte(v))
		}
		if strings.HasPrefix(text, "[OUT-OF-BAND USER MESSAGE") { // agent 干活时插的话
			_, text, _ = strings.Cut(text, "]\n")
			text = strings.TrimSuffix(strings.TrimSpace(text), "[/OUT-OF-BAND USER MESSAGE]")
		} else if hermesInternal.MatchString(text) {
			continue
		}
		s.say(m.str("role"), text, millis(m.num("timestamp")))
	}
	return s, nil
}

var hermesInternal = regexp.MustCompile(`^\[(IMPORTANT:|SYSTEM:|System:|CONTEXT|PRIOR CONTEXT|ASYNC DELEGATION)`)

// 秒或毫秒 → 毫秒
func millis(t float64) int64 {
	if t > 1e11 {
		return int64(t)
	}
	return int64(t * 1000)
}

// agy 没生成对话记录的会话。每一步是一段 protobuf，格式没有公开，只取认得的几个字段
func parseAgyDB(file string) (*parsed, error) {
	db, err := openDB(file)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	s := &parsed{id: agyID(file)}
	meta, err := rowsOf(db, "SELECT data FROM trajectory_metadata_blob WHERE id='main'")
	if err != nil {
		return nil, err
	}
	for _, m := range meta {
		s.cwd = pathOf(string(protoField([]byte(m.str("data")), 1, 1)))
	}
	steps, err := rowsOf(db, "SELECT step_type kind, step_payload data FROM steps WHERE step_type IN (14, 15) AND status IN (0, 3) ORDER BY idx") // 3 是已完成
	if err != nil {
		return nil, err
	}
	for _, r := range steps {
		b := []byte(r.str("data"))
		at, _ := binary.Uvarint(protoField(b, 5, 1, 1))
		if r.num("kind") == 14 {
			text := protoField(b, 19, 2)
			if text == nil {
				text = protoField(b, 19, 8)
			}
			s.say("user", string(text), int64(at)*1000)
			continue
		}
		for call := range protoValues(protoField(b, 20), 7) {
			s.call(string(protoField(call, 2)), protoField(call, 3))
		}
		text := protoField(b, 20, 1)
		if text == nil {
			text = protoField(b, 20, 8)
		}
		s.say("assistant", string(text), int64(at)*1000)
	}
	return s, s.untimed(file)
}

// 沿着字段号一层层往里取；变长整数取到的是它的原始字节
func protoField(b []byte, path ...uint64) []byte {
	for value := range protoValues(b, path[0]) {
		if len(path) == 1 {
			return value
		}
		return protoField(value, path[1:]...)
	}
	return nil
}
func protoValues(b []byte, field uint64) iter.Seq[[]byte] {
	return func(yield func([]byte) bool) {
		for len(b) > 0 {
			key, n := binary.Uvarint(b)
			if n <= 0 {
				return
			}
			b = b[n:]
			var value []byte
			switch key & 7 {
			case 0:
				_, n = binary.Uvarint(b)
				if n <= 0 {
					return
				}
				value, b = b[:n], b[n:]
			case 1, 5:
				n = map[uint64]int{1: 8, 5: 4}[key&7]
				if len(b) < n {
					return
				}
				b = b[n:]
				continue
			case 2:
				size, n := binary.Uvarint(b)
				if n <= 0 || size > uint64(len(b)-n) {
					return
				}
				value, b = b[n:n+int(size)], b[n+int(size):]
			default:
				return
			}
			if key>>3 == field && !yield(value) {
				return
			}
		}
	}
}
