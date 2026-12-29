package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const requestFixture = "昨天的订单为什么没有同步到 ERP"
const titleFixture = "订单同步异常排查"

func TestOrganizeTitles(t *testing.T) {
	emptyHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	check := func(name, request, wantName, wantRequest string) {
		t.Helper()
		if name != wantName || request != wantRequest {
			t.Fatalf("got %q / %q, want %q / %q", name, request, wantName, wantRequest)
		}
	}
	meta := M{"pid": 123, "cwd": "/work", "sessionId": idA, "name": titleFixture}
	put(t, ".claude/sessions/123.json", jsonl(meta))
	process := p(123, 1, "tty", "claude")
	name, request := naming{}.claudeTitle(process, "/work")
	check(name, request, titleFixture, "")
	name, request = naming{}.claudeTitle(process, "/wrong")
	check(name, request, "", "")
	process.started = time.Now().Add(time.Hour)
	name, request = naming{}.claudeTitle(process, "/work")
	check(name, request, "", "")
	process.started = noon
	delete(meta, "name")
	put(t, ".claude/sessions/123.json", jsonl(meta))
	meta["message"] = M{"role": "user", "content": requestFixture}
	file := ".claude/projects/-work/" + idA + ".jsonl"
	put(t, file, jsonl(meta))
	name, request = naming{}.claudeTitle(process, "/work")
	check(name, request, "", requestFixture)
	put(t, file, jsonl(meta, M{"type": "ai-title", "sessionId": idA, "aiTitle": "summary"}, M{"type": "custom-title", "sessionId": idA, "customTitle": titleFixture}))
	name, request = naming{}.claudeTitle(process, "/work")
	check(name, request, titleFixture, requestFixture)

	pi := ".pi/agent/sessions/--work--/test_" + idA + ".jsonl"
	put(t, pi, jsonl(M{"type": "session", "id": idA, "cwd": "/work"}, M{"type": "message", "message": meta["message"]}, M{"type": "session_info", "name": titleFixture}))
	name, request = transcriptTitle(home+"/"+pi, "pi", idA, "/work")
	check(name, request, titleFixture, requestFixture)
	name, request = transcriptTitle(home+"/"+pi, "pi", idB, "/work")
	check(name, request, "", "")
	trusted := false
	o := organizer{rex: func(v any, args ...string) error {
		return json.Unmarshal([]byte(jsonl(M{"records": []M{{"program": "pi", "trusted": trusted, "chosen": true, "command": []string{"pi", "--session", idA}}}})), v)
	}}
	if o.piRecord(&probe{}) != "" {
		t.Fatal("untrusted Pi record")
	}
	trusted = true
	if o.piRecord(&probe{}) != idA {
		t.Fatal("trusted Pi record")
	}

	putDB(t, ".gemini/antigravity-cli/conversation_summaries.db", `CREATE TABLE conversation_summaries(conversation_id, title, workspace_uris, nesting_depth);
 INSERT INTO conversation_summaries VALUES(?, ?, '["file:///work"]', 0)`, idA, titleFixture)
	if agyTitle(idA, "/work") != titleFixture || agyTitle(idA, "/other") != "" {
		t.Fatal("wrong workspace")
	}
	putDB(t, ".codex/state_5.sqlite", "CREATE TABLE threads(id, cwd, name, archived)")
	putDB(t, ".codex/thread_history_1.sqlite", "CREATE TABLE thread_items(thread_id,item_type,rollout_ordinal,item_json)")
	for _, id := range []string{idA, idB} {
		putDB(t, ".codex/state_5.sqlite", "INSERT INTO threads VALUES (?, '/work', ?, 0)", id, titleFixture)
		putDB(t, ".codex/thread_history_1.sqlite", "INSERT INTO thread_items VALUES (?, 'userMessage', 1, ?)", id, jsonl(M{"content": []M{{"type": "text", "text": requestFixture}}}))
	}
	put(t, ".codex/thread-writer-locks/"+idA+".lock", "")
	name, request = naming{}.codexTitle("", "/work", []string{requestFixture}, codexNames)
	check(name, request, titleFixture, requestFixture)
	name, request = naming{}.codexTitle("", "/work", []string{"unrelated"}, codexNames)
	check(name, request, "", "")
	put(t, ".codex/thread-writer-locks/"+idB+".lock", "")
	name, request = naming{}.codexTitle("", "/work", []string{requestFixture}, codexNames)
	check(name, request, "", "")
	put(t, ".codex/session_index.jsonl", jsonl(M{"id": idA, "thread_name": "Login flow"}))
	name, request = naming{}.codexTitle(idA, "/work", nil, codexNames)
	check(name, request, "Login flow", "")
}

func TestOrganizeModel(t *testing.T) {
	for _, bad := range []string{"密码是请不要发送", "这里是 token 不能发送", "日志 https://example.com", "text\nnew line", "sk-abcdefghi", "12345678", strings.Repeat("字", 181)} {
		if safeRequest(bad) != "" {
			t.Errorf("unsafe %q", bad)
		}
	}
	if safeRequest(requestFixture) != requestFixture {
		t.Fatal("safe request dropped")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir+":/bin:/usr/bin")
	t.Setenv("OUT", dir)
	for _, model := range []string{"haiku", "pi:local/small"} {
		bin, flag := "claude", "--no-session-persistence"
		if model != "haiku" {
			bin, flag = "pi", "--no-extensions"
		}
		script := `#!/bin/sh
echo "$@" > "$OUT/args"
cat > "$OUT/input"
echo '{"0":"订单同步异常排查"}'
`
		if err := os.WriteFile(dir+"/"+bin, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		o := organizer{ctx: t.Context(), model: model, state: map[string]string{}}
		w := rexWindow{ID: "w", Focus: "b", Label: "shell", hint: hint{"Pi task", "fallback", requestFixture}}
		s := rexSession{ID: "s", Label: "p", repo: project{"p", "p"}, Windows: []rexWindow{w}}
		plan := o.plan([]rexSession{s})
		if len(o.batch(slices.Repeat(plan, 20))) != 12 {
			t.Fatal("batch size")
		}
		answers := o.generate(o.batch(plan))
		args, _ := os.ReadFile(dir + "/args")
		var in map[string]string
		if !strings.Contains(string(args), flag) || strings.Contains(string(args), requestFixture) || readJSON(dir+"/input", &in) != nil || in["0"] != requestFixture {
			t.Fatalf("%s %v", args, in)
		}
		for _, changed := range []rexWindow{{ID: "w", Label: "manual", hint: w.hint}, {ID: "w", Label: "shell", Focus: "b", hint: hint{request: "a new request"}}, {ID: "w", Label: "shell", Focus: "other", hint: w.hint}} {
			stale := s
			stale.Windows = []rexWindow{changed}
			next := o.plan([]rexSession{stale})
			o.useAnswers(next, answers)
			if next[0].windows[0].Label == titleFixture {
				t.Fatal("stale result")
			}
		}
		o.useAnswers(plan, answers)
		o.remember(plan)
		if plan[0].windows[0].Label != titleFixture || len(o.batch(plan)) != 0 {
			t.Fatal("missing or repeated suggestion")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		o.ctx = ctx
		if o.generate(suggestions{{text: requestFixture}})[0].text != "" {
			t.Fatal("canceled request")
		}
	}
}

func TestOrganizeProjects(t *testing.T) {
	emptyHome(t)
	n := naming{Language: "zh", Aliases: map[string]string{"a": "Example", "b": "Example"}, Exclude: []string{"shared"}}
	for _, d := range []string{"a", "b", "shared", "other/a"} {
		put(t, d+"/.git/HEAD", "ref: refs/heads/main")
	}
	put(t, "linked/.git", "gitdir: "+home+"/a/.git/worktrees/topic\n")
	put(t, "linked/src/main.go", "")
	if err := os.Symlink(home+"/linked/src", home+"/alias"); err != nil {
		t.Fatal(err)
	}
	a := n.project(home + "/a")
	if a.name != "Example 项目" || n.project(home+"/alias") != a || n.project(home+"/b") != a || n.project(home+"/other/a") == a || n.project(home+"/shared").name != "" {
		t.Fatal("project mismatch")
	}
	o := organizer{state: map[string]string{}, naming: n}
	o.Conflict = []string{"Other"}
	var list []rexSession
	for i, label := range []string{"soft-bird", "soft-bird", "independent-task-name", "soft-bird", "soft-bird", "soft-bird"} {
		list = append(list, rexSession{ID: id(i), Label: label, repo: a, Windows: []rexWindow{{ID: "w" + id(i), Label: "shell"}}})
	}
	list[1].busy = true
	list[3].repo = project{}
	list[4].Windows[0].Label = "Other task"
	o.state[list[4].Windows[0].ID] = "manual"
	list[5].busy = true
	plan := o.plan(list)
	if plan[0].dest != list[1].ID || plan[1].dest != "" || plan[2].changed() || plan[3].changed() || plan[4].changed() || plan[5].dest != "" {
		t.Fatal("unsafe grouping")
	}
	o.state[list[0].ID] = digest("old")
	o.observe(list[0])
	if o.eligible(list[0]) {
		t.Fatal("manual label overwritten")
	}
}

func TestOrganizeEvents(t *testing.T) {
	sid := "session:" + idA
	s := rexSession{ID: sid, Revision: 5, Windows: []rexWindow{{ID: "window:" + idB}}}
	known := map[string]rexSession{sid: s}
	var e rexEvent
	e.Type = "session_event"
	e.Payload.ID = sid
	inner := &e.Payload.Event
	changed := map[string]bool{}
	for i := range 1000 {
		if i%2 == 0 {
			inner.Type = "window_created"
			inner.Payload.ID = s.Windows[0].ID
		} else {
			inner.Type = "session_view_changed"
			inner.Payload.Revision = 5
		}
		if id := e.target(known); id != "" {
			t.Fatal("self event")
		}
		inner.Type = "session_view_changed"
		inner.Payload.Revision = 6
		changed[e.target(known)] = true
	}
	if len(changed) != 1 || !changed[sid] {
		t.Fatal("event backlog")
	}
}

func TestOrganizeRex(t *testing.T) {
	fakeSystem(t, fake{proc: p(42, 1, "tty", "bash"), args: []string{"bash"}})
	put(t, "demo/.git/HEAD", "ref: refs/heads/main")
	sid, wid, bid := "session:"+idA, "window:"+idB, "block:"+idC
	rev, views, writes := 1, 0, 0
	label := "soft-bird"
	window := "shell"
	o := organizer{ctx: t.Context(), mode: "apply", known: map[string]rexSession{}}
	o.rex = func(v any, args ...string) error {
		reply := func(x any) error {
			raw, err := json.Marshal(x)
			if err != nil {
				return err
			}
			return json.Unmarshal(raw, v)
		}
		if args[0] == "ls" {
			return reply(M{"sessions": []M{{"session_id": sid}}})
		}
		if args[0] != "do" {
			return errors.New("unexpected call")
		}
		switch args[3] {
		case readViews:
			views++
			if views == 2 {
				rev++
				window = "bash"
			} // 人工改为另一个默认名
			return reply([]M{{"session_id": sid, "revision": rev, "label": label, "windows": []M{{"window_id": wid, "label": window, "focused_block_id": bid, "layers": []M{{"blocks": []M{{"block_id": bid}}}}}}}})
		case readBlocks:
			return reply([]M{{"OK": true, "Foreground": M{"PID": 42, "Cwd": home + "/demo"}}})
		case writeProject:
			var req struct{ Ops []operation }
			if json.Unmarshal([]byte(args[len(args)-1]), &req) != nil || len(req.Ops) != 1 || req.Ops[0].Label != "demo" || req.Ops[0].WID != "" {
				return fmt.Errorf("unsafe operation %+v", req)
			}
			writes++
			label = "demo"
			rev++
			return reply(M{"done": 1})
		}
		return errors.New("unexpected script")
	}
	for range 2 {
		if err := o.round(nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if writes != 1 || views != 6 || o.state[wid] != "manual" {
		t.Fatalf("writes=%d views=%d state=%v", writes, views, o.state)
	}
	if exists(filepath.Join(home, ".cache", "resume")) {
		t.Fatal("opened index")
	}

	// 同样的并发修改，强制模式不能按新快照重试。
	views, writes, label, window = 0, 0, "Pinned", "shell"
	forced := organizer{ctx: t.Context(), mode: "apply", force: true, known: map[string]rexSession{}, rex: o.rex}
	if err := forced.round(nil, nil); !errors.Is(err, errRevision) || writes != 0 || views != 2 {
		t.Fatalf("force retried a stale plan: %v, writes=%d, views=%d", err, writes, views)
	}
	if _, err := forced.inventory(nil); !errors.Is(err, errRevision) {
		t.Fatalf("model rescan accepted changed labels: %v", err)
	}
	// 新一轮允许覆盖已有名称，读回后仍保留手动会话的隔离。
	clear(forced.known)
	window = "Pinned tab"
	if err := forced.round(nil, nil); err != nil || writes != 1 || forced.state[sid] != "manual" {
		t.Fatalf("force lost session protection: %v, writes=%d, state=%v", err, writes, forced.state)
	}
}

func TestOrganizeIsolatedCLI(t *testing.T) {
	w := newWorld(t)
	w.write(w.home+"/.config/resume/organize.json", "bad config")
	w.match(w.run("--rename").stderr, "organize.json 格式有误")
	w.match(w.run("--rename", "--help").stderr, "resume --rename watch")
	w.match(w.run("--organize").stderr, "不认识的选项 --organize")
	w.equal(w.run("--json", "--", "--rename").code, 0)
	w.equal(w.run("--json", "订单").code, 0)
	w.equal(w.run("--hook").code, 0)
	w.pick("", until+"画架构图", "\x1b")
	w.equal(w.rexLog(), "")
	w.equal(exists(w.home+"/.local/state/rex-rename"), false)
}

func TestOrganizeCleanup(t *testing.T) {
	target := rexSession{ID: "session:" + idA, Label: "demo", Revision: 1, repo: project{"demo", "demo"}, Windows: []rexWindow{{ID: "window:" + idA, Label: "Pinned"}}}
	source := rexSession{ID: "session:" + idB, Label: "soft-bird", Revision: 1, repo: target.repo, Windows: []rexWindow{{ID: "window:" + idB, Label: "Task"}}}
	for _, scenario := range []string{"detached", "wrong owner", "write error", "cleanup error", "clean"} {
		t.Run(scenario, func(t *testing.T) {
			o := organizer{known: map[string]rexSession{}, state: map[string]string{}}
			moved, cleanup := false, false
			o.rex = func(v any, args ...string) error {
				reply := func(x any) error {
					data, err := json.Marshal(x)
					if err != nil {
						return err
					}
					return json.Unmarshal(data, v)
				}
				if args[0] == "ls" {
					if scenario == "detached" {
						return reply(M{"sessions": []rexSession{target, source}})
					}
					return reply(M{"sessions": []rexSession{target}})
				}
				switch args[3] {
				case readViews:
					a, b := target, source
					if moved {
						b.Windows = nil
						if scenario != "wrong owner" {
							a.Windows = append(slices.Clone(a.Windows), source.Windows...)
						}
					}
					return reply([]rexSession{a, b})
				case writeProject:
					if moved {
						return errors.New("repeated move")
					}
					if scenario == "write error" {
						return reply(M{"done": 0, "failed": "busy"})
					}
					moved = true
					return reply(M{"done": 1})
				case removeEmpty:
					cleanup = true
					if scenario == "cleanup error" {
						return errors.New("block check failed")
					}
					reason := ""
					if scenario == "detached" {
						reason = "仍有独立分屏"
					}
					return reply(M{source.ID: reason})
				}
				return errors.New("unexpected call")
			}
			err := o.apply(o.plan([]rexSession{target, source}))
			if (err == nil) != (scenario == "clean" || scenario == "detached") || cleanup != (scenario != "wrong owner" && scenario != "write error") {
				t.Fatalf("cleanup=%v error=%v", cleanup, err)
			}
			if _, ok := o.known[source.ID]; scenario == "detached" && !ok || scenario == "clean" && ok {
				t.Fatalf("source retained: %v", ok)
			}
		})
	}
}

func TestRenameLedger(t *testing.T) {
	sid, wid := "session:"+idA, "window:"+idB
	s := rexSession{ID: sid, Revision: 1, Label: "shell", repo: project{"repo", "demo"}, Windows: []rexWindow{{ID: wid, Label: "shell", hint: hint{name: "task"}}}}
	for _, mode := range []string{"partial", "timeout", "mismatch", "ok"} {
		t.Run(mode, func(t *testing.T) {
			o := organizer{state: map[string]string{}, known: map[string]rexSession{}, noMove: true, noCleanup: true}
			after := false
			o.rex = func(v any, args ...string) error {
				switch args[3] {
				case readViews:
					a := s
					a.Windows = slices.Clone(s.Windows)
					if after {
						a.Label = "demo"
						if mode != "partial" && mode != "mismatch" {
							a.Windows[0].Label = "task"
						}
					}
					b, _ := json.Marshal([]rexSession{a})
					return json.Unmarshal(b, v)
				case writeProject:
					after = true
					if mode == "timeout" {
						return context.DeadlineExceeded
					}
					if mode == "partial" {
						return json.Unmarshal([]byte(`{"done":1,"failed":"busy"}`), v)
					}
					return json.Unmarshal([]byte(`{"done":2}`), v)
				}
				return errors.New("unexpected cleanup")
			}
			err := o.apply(o.plan([]rexSession{s}))
			if (err == nil) != (mode == "ok") || o.log.renamed != map[string]int{"partial": 1, "ok": 2, "mismatch": 1}[mode] || o.log.unknown != map[string]int{"timeout": 2, "mismatch": 1}[mode] {
				t.Fatalf("%v %+v", err, o.log)
			}
			if mode != "ok" && o.state[wid] != "" {
				t.Fatal("unconfirmed label tracked")
			}
		})
	}
}

func TestRenameOnlyAndSkips(t *testing.T) {
	o := organizer{noMove: true, noCleanup: true, state: map[string]string{}}
	var ss []rexSession
	for i, label := range []string{"demo", "demo", "demo", "Pinned task", "demo"} {
		ss = append(ss, rexSession{ID: id(i), Label: label, repo: project{"p", "demo"}, Windows: []rexWindow{{Label: "Pinned"}}})
	}
	ss[2].busy = true
	ss[4].repo = project{}
	plan := o.plan(ss)
	for _, c := range plan {
		if c.changed() {
			t.Fatal("unexpected change", c)
		}
	}
	o.explain(plan)
	for _, r := range []string{"名称已符合规则", "手动设置的窗口名", "手动设置的会话名", "项目未知、已排除或涉及多个项目"} {
		if o.log.reasons[r] == 0 {
			t.Fatal(r)
		}
	}
	if strings.Contains(removeEmpty, "session.destroy") {
		t.Fatal("non-atomic destroy")
	}
}

func TestRenameBusyLabelsWithoutMoves(t *testing.T) {
	repo := project{"repo", "demo"}
	makeSession := func(id, window string, busy bool) rexSession {
		return rexSession{ID: id, Label: "soft-bird", repo: repo, busy: busy,
			Windows: []rexWindow{{ID: window, Label: "shell", hint: hint{name: "Login flow", origin: "codex"}}}}
	}
	busy := makeSession("session:"+idA, "window:"+idA, true)
	otherBusy := makeSession("session:"+idB, "window:"+idB, true)
	idle := makeSession("session:"+idC, "window:"+idC, false)
	for _, noMove := range []bool{true, false} {
		o := organizer{state: map[string]string{}, noMove: noMove}
		plan := o.plan([]rexSession{busy, otherBusy, idle})
		for _, c := range plan[:2] {
			if !c.eligible || c.dest != "" || c.name != "demo" || c.windows[0].Label != "Login flow" {
				t.Fatalf("busy labels should change without transfers: %+v", c)
			}
		}
		if !noMove && plan[2].dest != busy.ID {
			t.Fatalf("idle transfer unexpectedly blocked: %+v", plan[2])
		}
	}
}

func TestRenameMixedProjectEvidence(t *testing.T) {
	const idD = "dddddddd-4444-4444-8444-444444444444"
	fakeSystem(t,
		fake{proc: p(41, 1, "tty", "codex"), args: []string{"codex", "resume", idA}},
		fake{proc: p(42, 1, "tty", "pi"), args: []string{"pi"}},
		fake{proc: p(43, 1, "tty", "bash"), args: []string{"bash"}},
	)
	put(t, "a/.git/HEAD", "ref: refs/heads/main")
	put(t, "b/.git/HEAD", "ref: refs/heads/main")
	put(t, ".codex/session_index.jsonl", jsonl(M{"id": idA, "thread_name": "Login flow"}))
	win := func(wid, bid, label string) M {
		return M{"window_id": wid, "label": label, "focused_block_id": bid,
			"layers": []M{{"blocks": []M{{"block_id": bid, "host_id": "host"}}}}}
	}
	sid, other := "session:"+idA, "session:"+idB
	view := []M{
		{"session_id": sid, "revision": 1, "label": "soft-bird", "windows": []M{
			win("window:"+idA, "block:"+idA, "shell"),
			win("window:"+idB, "block:"+idB, "shell"),
			win("window:"+idC, "block:"+idC, "shell"),
		}},
		{"session_id": other, "revision": 1, "label": "a", "windows": []M{win("window:"+idD, "block:"+idD, "Pinned task")}},
	}
	o := organizer{ctx: t.Context(), state: map[string]string{}}
	o.rex = func(v any, args ...string) error {
		var result any
		switch args[3] {
		case readViews:
			result = view
		case readBlocks:
			var input struct{ Blocks []blockQuery }
			if err := json.Unmarshal([]byte(args[len(args)-1]), &input); err != nil {
				return err
			}
			var info []blockInfo
			for _, q := range input.Blocks {
				p := blockInfo{OK: true}
				switch q.BID {
				case "block:" + idA, "block:" + idD:
					p.Foreground.PID, p.Foreground.Cwd = 41, home+"/a"
				case "block:" + idB:
					p.Foreground.PID, p.Foreground.Cwd, p.Busy = 42, home+"/b", true
				default:
					p.Foreground.PID, p.Foreground.Cwd = 43, home
				}
				info = append(info, p)
			}
			result = info
		default:
			return errors.New("unexpected Rex request")
		}
		raw, _ := json.Marshal(result)
		return json.Unmarshal(raw, v)
	}
	sessions, err := o.evidence([]string{sid, other}, map[string]project{})
	if err != nil {
		t.Fatal(err)
	}
	sessions[0].Windows[1].hint = hint{name: "Build API", origin: "pi"}
	plan := o.plan(sessions)
	c := plan[0]
	if !c.busy || c.repo.name != "" || !c.eligible || c.name != c.Label || c.dest != "" ||
		c.windows[0].Label != "Login flow" || c.windows[0].origin != "codex" ||
		c.windows[1].Label != "Build API" || c.windows[2].Label != "shell" || plan[1].dest != "" {
		t.Fatalf("mixed projects should only rename valid project windows: %+v", plan)
	}
	sessions[0].Windows[1].hint.request = "build task details"
	sessions[0].Windows[2].hint = hint{request: "unknown project task"}
	o.Conflict = []string{"Build"}
	conflicted := o.plan(sessions)
	if conflicted[0].windows[0].Label != "Login flow" || conflicted[0].windows[1].Label != "shell" ||
		conflicted[0].windows[1].request != "" || conflicted[0].windows[2].request != "" || len(o.batch(conflicted)) != 0 {
		t.Fatalf("blocked windows must not be renamed by the model: %+v", conflicted)
	}
	o.Conflict = nil
	if err := os.Remove(home + "/.codex/session_index.jsonl"); err != nil {
		t.Fatal(err)
	}
	withoutIndex := organizer{ctx: t.Context(), state: map[string]string{}, rex: o.rex}
	withoutTitles, err := withoutIndex.evidence([]string{sid, other}, map[string]project{})
	if err != nil || withoutIndex.plan(withoutTitles)[0].windows[0].Label != "shell" {
		t.Fatalf("unindexed Codex window must not get a generic title: %v", err)
	}
	unknown := sessions[0]
	unknown.Windows = unknown.Windows[2:]
	unknown.repo = project{}
	if skipped := o.plan([]rexSession{unknown})[0]; skipped.eligible || skipped.changed() || skipped.reason != "项目未知、已排除或涉及多个项目" {
		t.Fatalf("unknown project should remain skipped: %+v", skipped)
	}
}

func TestRenameChangesBeforeWrite(t *testing.T) {
	s := rexSession{ID: "session:" + idA, Label: "shell", Revision: 1, repo: project{"repo", "demo"}, Windows: []rexWindow{{ID: "window:" + idB, Label: "shell", hint: hint{name: "task"}}}}
	o := organizer{state: map[string]string{}, known: map[string]rexSession{}}
	o.rex = func(v any, args ...string) error {
		if args[3] != readViews {
			t.Fatal("write on stale layout")
		}
		fresh := s
		fresh.Revision++
		b, _ := json.Marshal([]rexSession{fresh})
		return json.Unmarshal(b, v)
	}
	if err := o.apply(o.plan([]rexSession{s})); !errors.Is(err, errRevision) || o.log.renamed != 0 {
		t.Fatal(err)
	}
}

func TestRenameOnlyIsolatedTransferAndCleanup(t *testing.T) {
	a := rexSession{ID: "session:" + idA, Label: "demo", Revision: 1, repo: project{"repo", "demo"}, Windows: []rexWindow{{ID: "window:" + idA, Label: "Pinned"}}}
	b := rexSession{ID: "session:" + idB, Label: "shell", Revision: 1, repo: a.repo, Windows: []rexWindow{{ID: "window:" + idB, Label: "Manual"}}}
	o := organizer{state: map[string]string{}, known: map[string]rexSession{}, noMove: true, noCleanup: true}
	o.rex = func(v any, args ...string) error {
		switch args[3] {
		case readViews:
			raw, _ := json.Marshal([]rexSession{b})
			return json.Unmarshal(raw, v)
		case writeProject:
			var input struct{ Ops []operation }
			err := json.Unmarshal([]byte(args[len(args)-1]), &input)
			if err != nil || len(input.Ops) != 1 || input.Ops[0].Dest != "" || input.Ops[0].Label != "demo" {
				t.Fatal(input, err)
			}
			b.Label = "demo"
			return json.Unmarshal([]byte(`{"done":1}`), v)
		}
		t.Fatal("unexpected cleanup")
		return nil
	}
	if err := o.apply(o.plan([]rexSession{a, b})); err != nil || o.log.renamed != 1 || o.log.moved != 0 || o.log.cleaned != 0 {
		t.Fatal(err, o.log)
	}
}

func TestCleanupOnlyReadOnly(t *testing.T) {
	a, b := "session:"+idA, "session:"+idB
	o := organizer{known: map[string]rexSession{}}
	o.rex = func(v any, args ...string) error {
		var raw []byte
		switch args[3] {
		case readViews:
			raw, _ = json.Marshal([]rexSession{{ID: a, Revision: 1, Label: "empty"}, {ID: b, Revision: 2, Label: "busy", Windows: []rexWindow{{ID: "window:" + idB, Label: "work"}}}})
		case removeEmpty:
			if strings.Contains(args[len(args)-1], b) {
				t.Fatal("includes nonempty session")
			}
			raw, _ = json.Marshal(M{a: "仍有独立分屏"})
		default:
			t.Fatal("unexpected mutation")
		}
		return json.Unmarshal(raw, v)
	}
	if e := o.inspectEmpty([]string{a, b}); e != nil || o.log.skipped != 2 || o.log.reasons["保留会话，仍有独立分屏"] != 1 || o.log.cleaned != 0 {
		t.Fatal(e, o.log)
	}
}

func TestRenameApplyMessages(t *testing.T) {
	w := newWorld(t)
	w.write(w.home+"/bin/rex", "#!/bin/sh\necho '{\"sessions\":[]}'\n")
	w.env = append(w.env, "PATH="+w.home+"/bin:/bin:/usr/bin")
	w.match(w.run("--rename", "--verbose").stderr, "本地命名.*0 个窗口")
	for _, config := range []string{"{}", `{"language":"zh"}`, `{"language":"en"}`} {
		w.write(w.home+"/.config/resume/organize.json", config)
		res := w.run("--rename", "apply", "--rename-only", "--model", "haiku")
		w.equal(res.code, 0)
		w.match(res.stdout, "没有找到会话")
		w.match(res.stdout, "执行.*改名 0.*跳过 0")
		w.match(res.stderr, "没有.*请求.*未调用")
	}
}

func TestFailedModelDoesNotBlockRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	o := organizer{ctx: ctx, mode: "apply", model: "haiku", state: map[string]string{}}
	s := rexSession{ID: "s", Label: "demo", repo: project{"p", "demo"}, Windows: []rexWindow{
		{ID: "w", Label: "shell", hint: hint{"Claude 开发", "fallback", requestFixture}},
	}}
	plan := o.plan([]rexSession{s})
	o.useAnswers(plan, o.generate(o.batch(plan)))
	o.remember(plan)
	if len(o.batch(plan)) != 1 {
		t.Fatal("failed model response blocked the next apply")
	}
}

func TestRejectedCodexTitleCanUseVerifiedRequest(t *testing.T) {
	process := p(45, 1, "tty", "codex")
	fakeSystem(t, fake{proc: process, args: []string{"codex", "resume", idA}})
	t.Setenv("CODEX_HOME", "")
	putDB(t, ".codex/state_5.sqlite", "CREATE TABLE threads(id, cwd, name, archived)")
	putDB(t, ".codex/state_5.sqlite", "INSERT INTO threads VALUES (?, '/work', 'Login flow', 0)", idA)
	putDB(t, ".codex/thread_history_1.sqlite", "CREATE TABLE thread_items(thread_id,item_type,rollout_ordinal,item_json)")
	putDB(t, ".codex/thread_history_1.sqlite", "INSERT INTO thread_items VALUES (?, 'userMessage', 1, ?)", idA, jsonl(M{"content": []M{{"type": "text", "text": requestFixture}}}))
	o := organizer{naming: naming{Language: "zh"}, model: "haiku"}
	var pane probe
	pane.Foreground.Cwd = "/work"
	index := func() map[string]string { return map[string]string{idA: "Login flow"} }
	for _, prompt := range []string{"unrelated", requestFixture} {
		o.rex = func(v any, args ...string) error {
			return json.Unmarshal([]byte(jsonl(M{"Content": "› " + prompt})), v)
		}
		h := o.title(&pane, process, index)
		if (h.request == requestFixture) != (prompt == requestFixture) {
			t.Fatal("unexpected request", h)
		}
	}
}

func TestOrganizeForceCLI(t *testing.T) {
	w := newWorld(t)
	w.match(w.run("--rename", "watch", "--force").stderr, "改名参数冲突")
	w.match(w.run("--rename", "--force", "--labels=false").stderr, "改名参数冲突")
	w.match(w.run("--rename", "--force", "--cleanup-only").stderr, "改名参数冲突")
	w.match(w.run("--rename", "--help").stderr, "--force 仅用于预览和 apply")
	for _, shell := range []string{"bash", "zsh", "fish"} {
		w.equal(strings.Count(w.run("--completion", shell).stdout, "--force"), 2)
	}
}

func TestOrganizeForce(t *testing.T) {
	repo := project{"repo", "demo"}
	manual := rexSession{ID: "session:" + idA, Label: "Custom Session", repo: repo, Windows: []rexWindow{
		{ID: "window:" + idA, Label: "Custom Title", hint: hint{name: "Login flow", origin: "codex"}},
		{ID: "window:" + idB, Label: "Keep Me", hint: hint{name: "Codex 开发", origin: "fallback"}},
		{ID: "window:" + idC, Label: "shell", hint: hint{name: "Codex 开发", origin: "fallback"}},
	}}
	excluded := rexSession{ID: "session:" + idB, Label: "Shared", Windows: []rexWindow{{ID: "e", Label: "shell"}}}
	conflicted := rexSession{ID: "session:" + idC, Label: "Custom", repo: repo, Windows: []rexWindow{{ID: "c", Label: "Other task"}}}
	other := rexSession{ID: "other", Label: "demo", repo: repo, Windows: []rexWindow{
		{ID: "w", Label: "demo terminal", hint: hint{name: "Codex 开发", origin: "fallback"}},
	}}

	state := map[string]string{manual.ID: "manual", manual.Windows[0].ID: "manual"}
	n := naming{Conflict: []string{"Other"}}
	normal := organizer{state: state, naming: n}
	if p := normal.plan([]rexSession{manual, excluded, conflicted}); p[0].changed() || p[1].changed() || p[2].changed() {
		t.Fatalf("normal mode should skip manual/excluded/conflicted: %+v", p)
	}
	forced := organizer{state: state, force: true, naming: n}
	plan := forced.plan([]rexSession{manual, excluded, conflicted, other})
	if !plan[0].eligible || plan[0].name != "demo" ||
		plan[0].windows[0].Label != "Login flow" ||
		plan[0].windows[1].Label != "Keep Me" || plan[0].windows[2].Label != "Codex 开发" {
		t.Fatalf("unexpected forced plan: %+v", plan[0])
	}
	if plan[1].changed() || plan[2].changed() || plan[3].windows[0].Label != "Codex 开发" || plan[3].dest != "" {
		t.Fatalf("unexpected forced grouping or window title: %+v", plan)
	}
	other.busy = true
	if p := forced.plan([]rexSession{manual, other}); p[0].dest != "" || p[1].dest != "" {
		t.Fatal("manual session joined a transfer", p)
	}
}

func TestOrganizeForceModel(t *testing.T) {
	o := organizer{force: true, model: "haiku", state: map[string]string{}}
	s := rexSession{ID: "s", Label: "demo", repo: project{"repo", "demo"}}
	for i := range 13 {
		w := rexWindow{ID: fmt.Sprintf("w%02d", i), Label: titleFixture, hint: hint{"订单", "keyword", requestFixture}}
		o.state["model:"+w.ID] = digest(w.ID + w.request)
		o.state[w.ID] = digest(w.Label)
		s.Windows = append(s.Windows, w)
	}
	plan := o.plan([]rexSession{s})
	batch := o.batch(plan)
	if len(batch) != 12 || batch[0].wid != "w00" || o.state["force-next"] != "" {
		t.Fatal("wrong preview batch", batch)
	}
	for i := range batch {
		batch[i].text = ""
	}
	o.useAnswers(plan, batch)
	o.remember(plan)
	if plan[0].changed() || o.state["force-next"] != "" {
		t.Fatal("failed refresh changed titles or skipped the batch")
	}
	batch[0].text = "刷新订单同步"
	o.useAnswers(plan, batch)
	o.remember(plan)
	if plan[0].windows[0].Label != batch[0].text || plan[0].windows[12].Label != titleFixture {
		t.Fatal("only answered windows should change", plan)
	}
	slices.Reverse(s.Windows)
	plan = o.plan([]rexSession{s})
	last := o.batch(plan)
	if len(last) != 1 || last[0].wid != "w12" {
		t.Fatal("second batch", last)
	}
	last[0].text = "订单同步复查"
	o.useAnswers(plan, last)
	o.remember(plan)
	o.force = false
	if o.state["force-next"] != "" || len(o.batch(o.plan([]rexSession{s}))) != 0 {
		t.Fatal("stale batch cursor or repeated model request")
	}
}

func TestOrganizeForceTab(t *testing.T) {
	fakeSystem(t, fake{proc: p(40, 1, "", "ghostty")}, fake{proc: p(41, 40, "/dev/ttys001", "login")}, fake{proc: p(42, 41, "/dev/ttys001", "zsh")})
	dir := home
	system.cwd = func(pid int) string {
		if pid == 41 {
			return ""
		}
		return dir + "/demo"
	}
	put(t, "demo/.git/HEAD", "ref: refs/heads/main")
	fakeCommand(t, map[string]string{"osascript": "uid\t/dev/ttys001\tCustom\t."})
	tabNormal := organizer{state: map[string]string{}}
	if err := tabNormal.tabRound("ghostty", false); err != nil || tabNormal.log.reasons["手动设置的标题"] != 1 {
		t.Fatalf("expected manual tab skip: %v %+v", err, tabNormal.log)
	}
	tabForced := organizer{state: map[string]string{}, force: true}
	if err := tabForced.tabRound("ghostty", false); err != nil || tabForced.log.planned != 1 {
		t.Fatalf("expected forced tab plan: %v %+v", err, tabForced.log)
	}
}
