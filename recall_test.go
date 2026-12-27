package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

func (w *world) conversation(n int, cwd, prompt string, age time.Duration) {
	w.Helper()
	w.write(fmt.Sprintf("%s/.pi/agent/sessions/retro/%d.jsonl", w.home, n), jsonl(
		M{"type": "session", "id": id(n), "cwd": cwd},
		piMessage(time.Now().Add(-age).UTC().Format(time.RFC3339), prompt)))
}

func TestProjectFollowsWorktreesAndClones(t *testing.T) {
	w := newWorld(t)
	linked, mirror := w.home+"/fix42", w.home+"/second clone"
	w.git(w.repo, "remote", "add", "origin", "https://user:private@example.org/team/app.git")
	w.git(w.repo, "worktree", "add", "-q", "-b", "fix42", linked)
	for dir, remote := range map[string]string{mirror: "git@example.org:team/app.git", w.repo + "-fork": "git@example.org:other/app.git", w.repo + "/vendor": "ssh://git@example.org/team/nested.git"} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		w.git(dir, "init", "-q")
		w.git(dir, "remote", "add", "origin", remote)
	}
	for i, d := range []string{w.repo, linked, mirror, w.repo + "-fork", w.repo + "/vendor"} {
		w.conversation(i+7, d, "atlas", time.Hour)
	}
	w.conversation(12, linked, "atlas", 240*time.Hour)
	for _, dir := range []string{linked, w.repo, mirror} {
		r := w.run("--json", "project:"+dir, "agent:pi", "date:<7d", "atlas")
		var rows []struct {
			ID       string
			Evidence string `json:"project_evidence"`
		}
		if err := json.Unmarshal([]byte(r.stdout), &rows); err != nil {
			t.Fatal(err, r.stderr)
		}
		var got []string
		for _, row := range rows {
			if row.Evidence != "git_common_dir" && row.Evidence != "origin" {
				t.Fatal(row)
			}
			got = append(got, row.ID)
		}
		slices.Sort(got)
		w.equal(fmt.Sprint(got), fmt.Sprint([]string{id(7), id(8), id(9)}))
	}
	w.equal(w.run("--json", "project:"+w.home).code, 1)
}

func TestRecordedProjectSurvivesPathReuse(t *testing.T) {
	w := newWorld(t)
	linked := w.home + "/temporary"
	w.git(w.repo, "worktree", "add", "-q", "-b", "temporary", linked)
	w.conversation(7, linked, "zebratrace", time.Hour)
	w.equal(len(w.json("zebratrace")), 1)
	w.git(w.repo, "worktree", "remove", linked)
	w.match(w.run("--json", "project:"+w.repo, "zebratrace").stdout, `"project_evidence":"recorded_session"`)
	w.git(w.repo, "init", "-q", linked)
	w.conversation(8, linked, "zebratrace", time.Minute)
	w.conversation(7, linked, "zebratrace again", time.Minute)
	for dir, n := range map[string]int{linked: 8, w.repo: 7} {
		rows := w.json("project:"+dir, "zebratrace")
		if len(rows) != 1 || rows[0].ID != id(n) {
			t.Errorf("%s: %+v", dir, rows)
		}
	}
}

func TestCodexOriginSurvivesMissingCheckout(t *testing.T) {
	w := newWorld(t)
	w.git(w.repo, "remote", "add", "origin", "ssh://git@example.org:22/team/app")
	w.write(w.home+"/.codex/sessions/c.jsonl", jsonl(
		M{"type": "session_meta", "payload": M{"id": id(7), "cwd": w.home + "/gone", "source": "cli", "git": M{"repository_url": "https://user:private@example.org/team/app.git?token=private"}}},
		M{"type": "response_item", "payload": M{"type": "message", "role": "user", "content": "quartz"}}))
	r := w.run("--json", "project:"+w.repo, "agent:codex")
	w.match(r.stdout, id(7))
	if strings.Contains(r.stdout+r.stderr, "private@example") {
		t.Fatal("remote credentials leaked")
	}
}

func TestProjectPagesCoverEverySessionOnce(t *testing.T) {
	w := newWorld(t)
	other := w.home + "/other"
	w.git(w.repo, "init", "-q", other)
	for n := range 90 {
		dir, age := w.repo, time.Hour
		if n >= 45 {
			dir, age = other, time.Minute
		}
		w.conversation(n+10, dir, "quartz PRIVATE_BODY", age)
	}
	w.equal(len(w.json("quartz")), 20)
	base := []string{"--json", "project:" + w.repo, "quartz", "--metadata-only"}
	all := w.run(append(base, "--all")...)
	var rows []item
	if err := json.Unmarshal([]byte(all.stdout), &rows); err != nil {
		t.Fatal(err, all.stderr)
	}
	w.equal(len(rows), 45)
	if strings.Contains(all.stdout, "PRIVATE_BODY") || strings.Contains(all.stdout, `"excerpts"`) {
		t.Fatal("transcript in metadata")
	}
	seen := map[string]bool{}
	for _, offset := range []int{0, 20, 40, 60} {
		r := w.run(append(base, "--limit", "20", "--offset", fmt.Sprint(offset))...)
		var page struct {
			Total int
			Items []item
		}
		if err := json.Unmarshal([]byte(r.stdout), &page); err != nil {
			t.Fatal(err, r.stderr)
		}
		w.equal(page.Total, 45)
		w.equal(len(page.Items), max(0, min(20, 45-offset)))
		for i, s := range page.Items {
			w.equal(s.Cwd, w.repo)
			w.equal(s.ID, rows[offset+i].ID)
			seen[s.ID] = true
		}
	}
	w.equal(len(seen), 45)
	for _, args := range [][]string{{"--limit", "0"}, {"--offset", "-1"}, {"--limit", "2", "--all"}, {"--offset", "2"}, {"--limit", "abc"}} {
		w.equal(w.run(append([]string{"--json"}, args...)...).code, 1)
	}
}

func TestInspectMessagesByRoleAndContext(t *testing.T) {
	w := newWorld(t)
	at := "2026-12-12T10:00:00Z"
	w.write(w.home+"/.codex/sessions/q.jsonl", jsonl(
		M{"type": "session_meta", "payload": M{"id": id(7), "cwd": w.repo, "source": "cli"}},
		M{"type": "response_item", "timestamp": at, "payload": M{"type": "message", "role": "user", "content": []M{{"type": "input_text", "text": "decide"}}}},
		M{"type": "response_item", "payload": M{"type": "function_call_output", "output": "PRIVATE_TOOL"}},
		M{"type": "response_item", "payload": M{"type": "message", "role": "assistant", "content": "SQLite works"}},
		M{"type": "response_item", "payload": M{"type": "message", "role": "user", "content": "ship"}},
		M{"type": "response_item", "payload": M{"type": "message", "role": "assistant", "content": "omitted"}}))
	w.write(w.home+"/.pi/agent/sessions/x/new.jsonl", jsonl(
		M{"type": "session", "id": id(8), "cwd": w.repo}, piMessage(at, "hello"),
		M{"type": "message", "message": M{"role": "toolResult", "content": []M{{"type": "text", "text": "PRIVATE_TOOL"}}}}))
	for _, c := range []struct {
		n, line    int
		prompt, at string
	}{
		{1, 3, "排查 100%_失败 的订单", "2026-12-01T00:00:00Z"}, {7, 2, "decide", at}, {8, 2, "hello", at},
	} {
		r := w.run("--show", id(c.n), "--json", "--role", "user")
		var rows []struct {
			Role, Text, Time, File string
			Line                   int
		}
		if err := json.Unmarshal([]byte(r.stdout), &rows); err != nil || len(rows) == 0 {
			t.Fatal(err, r)
		}
		m := rows[0]
		w.equal(m.Role, "user")
		w.equal(m.Text, c.prompt)
		w.equal(m.Time, c.at)
		w.equal(m.Line, c.line)
		w.equal(exists(m.File), true)
		for _, row := range rows {
			w.equal(row.Role, "user")
		}
		if strings.Contains(r.stdout, "PRIVATE_TOOL") {
			t.Fatal("tool result leaked")
		}
	}
	r := w.run("--json", "--show", id(7), "--context", "1", "sqlite")
	w.match(r.stdout, "decide.*SQLite works.*ship")
	if strings.Contains(r.stdout, "omitted") || strings.Contains(r.stdout, "PRIVATE_TOOL") {
		t.Fatal(r)
	}
	for _, n := range []int{1, 7, 8} {
		r = w.run("--show", id(n), "--json", "--include-tools")
		w.match(r.stdout, `"role":"tool".*(工具输出词|PRIVATE_TOOL)`)
	}
	w.equal(w.run("--show", id(7), "--json", "absent").stdout, "[]\n")
	w.equal(w.run("--show", id(7), "--json", "--context", "9999", "x").code, 1)
	w.equal(w.run("--show", id(7), "--json", "--role", "system").code, 1)
}

func TestSubagentsRequireOptInAndStaySeparate(t *testing.T) {
	w := newWorld(t)
	w.write(w.home+"/.pi/agent/sessions/x/worker.jsonl", jsonl(
		M{"type": "session", "id": id(7), "cwd": w.repo}, M{"type": "session_info", "name": "subagent-review"}, piMessage("2026-12-12T10:00:00Z", "zirconium")))
	for i, source := range []any{M{"subagent": M{"thread_spawn": M{"parent_thread_id": id(1)}}}, "exec", "mcp"} {
		w.write(fmt.Sprintf("%s/.codex/sessions/w%d.jsonl", w.home, i), jsonl(
			M{"type": "session_meta", "payload": M{"id": id(i + 8), "cwd": w.repo, "source": source}},
			M{"type": "response_item", "payload": M{"type": "message", "role": "user", "content": "zirconium"}}))
	}
	w.write(w.home+"/.claude/projects/p1/"+id(1)+"/subagents/agent-abc.jsonl", jsonl(
		M{"type": "user", "isSidechain": true, "sessionId": id(1), "agentId": "abc", "cwd": w.repo, "message": M{"content": "zirconium"}}))
	w.equal(len(w.json("zirconium")), 0)
	for range 2 {
		r := w.run("--json", "project:"+w.repo, "--include-subagents", "zirconium")
		var rows []struct {
			ID       string
			Subagent bool
		}
		if err := json.Unmarshal([]byte(r.stdout), &rows); err != nil {
			t.Fatal(err, r.stderr)
		}
		w.equal(len(rows), 3)
		for _, row := range rows {
			w.equal(row.Subagent, true)
			w.equal(slices.Contains([]string{id(7), id(8), "agent-abc"}, row.ID), true)
			w.match(w.run("--show", row.ID, "--json", "--include-subagents").stdout, "zirconium")
			w.equal(w.run("--show", row.ID, "--json").code, 1)
		}
	}
	w.equal(len(w.json("zirconium")), 0)
}

func TestRecallSkillGuidesVerificationBeforeReopening(t *testing.T) {
	w := newWorld(t)
	skill := w.run("--skill").stdout
	for _, step := range []string{"project:.", "--metadata-only", "--context", "git status", "gh issue", "--show", "resume -o", "模型服务商", "稳定契约", "下一步"} {
		if !strings.Contains(skill, step) {
			t.Errorf("skill missing %s", step)
		}
	}
}

func TestProjectFromLocalOriginAndLinkedGitDirectory(t *testing.T) {
	w := newWorld(t)
	source := w.home + "/upstream"
	w.git(w.repo, "clone", "-q", "--bare", w.repo, source)
	linked := w.home + "/feature"
	w.git(source, "worktree", "add", "-q", "-b", "other", linked)
	mirror := w.home + "/mirror"
	w.git(w.repo, "clone", "-q", source, mirror)
	w.git(w.repo, "remote", "add", "origin", "file://"+source)
	w.conversation(7, w.repo, "quartz", time.Hour)
	w.conversation(8, mirror, "quartz", time.Hour)
	w.conversation(9, linked, "quartz", time.Hour)
	w.equal(len(w.json("project:"+mirror, "quartz")), 2)
	w.equal(len(w.json("project:"+linked, "quartz")), 1)
}

func TestRecallBoundsLargeMessages(t *testing.T) {
	w := newWorld(t)
	var rows = []M{{"type": "session", "id": id(7), "cwd": w.repo}}
	for i := range 55 {
		rows = append(rows, piMessage("2026-12-12T10:00:00Z", fmt.Sprintf("prompt %d", i)))
	}
	long := strings.Repeat("文", 3200)
	rows = append(rows, piMessage("2026-12-12T10:01:00Z", long+" quartz "+long+" bisque "+long+" cerulean "+long))
	w.write(w.home+"/.pi/agent/sessions/x/long.jsonl", jsonl(rows...))
	hits := w.json("agent:pi", "quartz", "bisque", "cerulean")
	w.equal(len(hits), 1)
	w.equal(len(hits[0].Excerpts), 2)
	for _, e := range hits[0].Excerpts {
		w.equal(len([]rune(e)), 164)
	}
	for _, needle := range []string{"", "quartz"} {
		r := w.run("--show", id(7), "--json", needle)
		var messages []struct {
			Text      string
			Truncated bool
		}
		if err := json.Unmarshal([]byte(r.stdout), &messages); err != nil {
			t.Fatal(err, r)
		}
		if needle == "" {
			w.equal(len(messages), 50)
			w.equal(messages[0].Text, "prompt 6")
		} else {
			w.equal(len(messages), 1)
			w.equal(strings.Contains(messages[0].Text, needle), true)
		}
		last := messages[len(messages)-1]
		w.equal(last.Truncated, true)
		w.equal(len([]rune(last.Text)), 2000)
	}
}

func TestUnconfirmedSessionStaysOutAfterDirectoryReuse(t *testing.T) {
	w := newWorld(t)
	dir := w.home + "/abandoned"
	w.conversation(9, dir, "quartz", time.Hour)
	w.equal(len(w.json("quartz")), 1)
	w.git(w.repo, "init", "-q", dir)
	w.conversation(9, dir, "quartz appended", time.Hour)
	w.equal(len(w.json("project:"+dir, "quartz")), 0)
}

func TestHookRecordsProjectBeforeFirstSearch(t *testing.T) {
	w := newWorld(t)
	dir := w.home + "/shortlived"
	w.git(w.repo, "worktree", "add", "-q", "-b", "short", dir)
	payload, _ := json.Marshal(M{"session_id": id(7), "cwd": dir})
	w.equal(w.runIn(string(payload), "--hook").stdout, "{}\n")
	w.conversation(7, dir, "quartz", time.Hour)
	w.git(w.repo, "worktree", "remove", dir)
	w.match(w.run("--json", "project:"+w.repo, "quartz").stdout, id(7))
}

func BenchmarkRecall(b *testing.B) {
	w := newWorld(b)
	for i := range 5000 {
		w.pi(i, fmt.Sprintf("quartz session %d", i))
	}
	w.equal(len(w.json("quartz")), 20)
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"default", []string{"quartz"}},
		{"page", []string{"project:" + w.repo, "quartz", "--metadata-only", "--limit", "20"}},
		{"all", []string{"project:" + w.repo, "--metadata-only", "--all"}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			args := append([]string{"--json"}, tc.args...)
			for b.Loop() {
				if r := w.run(args...); r.code != 0 {
					b.Fatal(r.stderr)
				}
			}
		})
	}
}

func TestRecallSummaryInBundledSkill(t *testing.T) {
	w := newWorld(t)
	r := w.run("--skill")
	w.equal(r.code, 0)
	_, section, ok := strings.Cut(r.stdout, "### 回顾项目进展")
	if !ok {
		t.Fatal("missing recall workflow")
	}
	section, _, _ = strings.Cut(section, "\n### JSON")
	for _, scenario := range []struct {
		name  string
		steps []string
	}{
		{"short and expanded requests", []string{"recall", "TL;DR", "recap", "下一步"}},
		{"scope before search", []string{"用户点名", "对话主线", "插入任务", "当前目录兜底", "答偏", "跨目录", "project:."}},
		{"evidence limits", []string{"已实现", "已发布", "线上验证", "验收标准"}},
		{"host capabilities", []string{"Claude Code", "Pi", "Antigravity", "Codex", "其他宿主", "历史会话的 agent"}},
		{"isolated summary", []string{"当前 harness", "小模型", "最多调用一次", "脱敏", "不继承", "禁用工具"}},
		{"grounding and fallback", []string{"来源编号", "会话 ID", "无结果", "不可用", "当前会话直接"}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			for _, step := range scenario.steps {
				if !strings.Contains(section, step) {
					t.Errorf("missing %q in recall instructions", step)
				}
			}
		})
	}
}

func TestRecallUsesOnlyTheCallingHarness(t *testing.T) {
	w := newWorld(t)
	_, script, ok := strings.Cut(w.run("--skill").stdout, "```sh\n")
	if !ok {
		t.Fatal("missing isolated fallback")
	}
	script, _, _ = strings.Cut(script, "\n```")
	for _, host := range []string{"pi", "claude"} {
		w.write(w.home+"/"+host, "#!/bin/sh\necho "+host+" \"$@\"\n/bin/cat\n")
	}
	for _, tc := range []struct{ host, model, args string }{
		{"pi", "local/small", "pi -p --model local/small .*--no-session .*--no-tools .*--no-mcp"},
		{"claude", "", "claude -p --model haiku .*--tools .*--no-session-persistence"},
		{"pi", "", ""}, {"agy", "", ""}, {"other", "", ""},
	} {
		cmd := exec.Command("/bin/sh", "-c", script, "recall", tc.host, tc.model)
		cmd.Env = []string{"PATH=" + w.home, "prompt=Summarize facts only."}
		cmd.Dir = w.home
		const evidence = `{"mode":"recap","facts":{"S1":"$(exit 7) pending"}}`
		cmd.Stdin = strings.NewReader(evidence)
		out, err := cmd.Output()
		if tc.args == "" {
			if err == nil || len(out) > 0 {
				t.Errorf("unexpected call for %q: %s", tc.host, out)
			}
			continue
		}
		if err != nil {
			t.Fatal(tc.host, err)
		}
		parts := strings.SplitN(string(out), "\n", 2)
		w.match(parts[0], "^"+tc.args)
		if len(parts) != 2 || parts[1] != evidence {
			t.Errorf("expected one call with unchanged stdin: %s", out)
		}
	}
}
