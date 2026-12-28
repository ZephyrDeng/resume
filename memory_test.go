package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (w *world) recall(event M) string {
	w.Helper()
	r := w.runIn(jsonl(event), "--recall")
	w.equal(r.code, 0)
	w.equal(r.stderr, "")
	if r.stdout == "{}\n" {
		return ""
	}
	var out struct {
		HookSpecificOutput struct{ HookEventName, AdditionalContext string }
	}
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil || out.HookSpecificOutput.AdditionalContext == "" {
		w.Fatalf("invalid hook response %q: %v", r.stdout, err)
	}
	w.equal(out.HookSpecificOutput.HookEventName, event["hook_event_name"])
	return out.HookSpecificOutput.AdditionalContext
}

func TestMemoryHook(t *testing.T) {
	w := newWorld(t)
	w.env = append(w.env, "RESUME_JEV_URL=http://127.0.0.1:1", "RESUME_AUTO_UPDATE=1")
	submit := M{"hook_event_name": "UserPromptSubmit", "session_id": id(7), "cwd": w.repo, "prompt": "quartz webhook 重试"}
	w.claude(7, w.repo, "quartz webhook 重试 当前会话", "main", "", "cli")
	w.claude(8, w.repo, "quartz webhook 重试 隐藏任务", "main", "", "sdk-cli")
	w.conversation(9, w.repo, "quartz 单词撞车", time.Minute)
	w.equal(w.recall(submit), "")

	w.write(w.home+"/.pi/agent/sessions/old/memory.jsonl", jsonl(
		M{"type": "session", "id": id(10), "cwd": w.home + "/other"},
		piMessage("2026-10-02T00:00:00Z", "quartz webhook 重试怎么处理？"),
		M{"type": "message", "timestamp": "2026-10-02T00:00:00Z", "message": M{"role": "assistant", "content": "我先查一下。"}},
		M{"type": "message", "timestamp": "2026-10-02T00:00:01Z", "message": M{"role": "assistant", "content": "用 invoice_id 做幂等键，有效期 72 小时。"}},
		piMessage("2026-10-02T00:00:02Z", "后面的话不相关")))
	got := w.recall(submit)
	for _, want := range []string{"pi", id(10), "2026-10-02", "invoice_id", "quartz webhook"} {
		w.match(got, want)
	}
	if strings.Contains(got, w.home) || strings.Contains(got, "不相关") {
		t.Fatal(got)
	}
	w.equal(w.recall(submit), "")
	w.claude(7, w.repo, "新的话题", "main", "", "cli")
	submit["session_id"] = id(11)
	w.match(w.recall(submit), "invoice_id")
	files, _ := filepath.Glob(w.home + "/.cache/resume/recall/*.json")
	w.equal(len(files), 2)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil || strings.Contains(string(b), "quartz") || strings.Contains(string(b), "invoice_id") {
			t.Fatal("deduplication cache must contain only fingerprints", err)
		}
	}
}

func TestMemoryGainsContext(t *testing.T) {
	w := newWorld(t)
	w.conversation(7, w.repo, "quartz", 0)
	w.claude(8, w.repo, "quartz rainstorm 上次选了退避", "main", "", "cli")
	w.equal(w.recall(M{"hook_event_name": "UserPromptSubmit", "session_id": id(7), "prompt": "quartz"}), "")
	post := M{"hook_event_name": "PostToolUse", "session_id": id(7), "tool_name": "Read",
		"tool_input": M{"file_path": "other.go"}, "tool_response": "quartz rainstorm"}
	w.equal(w.recall(post), "")
	post["tool_input"] = M{"file_path": "rainstorm.go"}
	w.match(w.recall(post), "退避")
	w.equal(w.recall(post), "")
	post["session_id"] = id(12)
	w.equal(w.recall(post), "")

	w.conversation(12, w.repo, "quartz", 0)
	submit := M{"hook_event_name": "UserPromptSubmit", "session_id": id(12), "prompt": "rainstorm"}
	w.match(w.recall(submit), "退避")
	submit["prompt"] = "无关话题"
	w.equal(w.recall(submit), "")
}

func TestMemoryHiddenReceiver(t *testing.T) {
	w := newWorld(t)
	w.claude(7, w.repo, "quartz", "main", "", "sdk-cli")
	w.conversation(8, w.repo, "quartz rainstorm 不重复扣款", 0)
	post := M{"hook_event_name": "PostToolUse", "session_id": id(7), "tool_name": "Read",
		"tool_input": M{"file_path": w.home + "/some/deep/directory/rainstorm.go"}}
	w.equal(w.recall(post), "")
	post["transcript_path"] = w.home + "/some/other/file.jsonl"
	w.equal(w.recall(post), "")
	post["transcript_path"] = w.home + "/.claude/projects/p7/" + id(7) + ".jsonl"
	w.match(w.recall(post), "不重复扣款")
}

func TestMemoryRequiresDistinctEvidence(t *testing.T) {
	w := newWorld(t)
	w.conversation(7, w.repo, "帮我看看 quartz webhook 重试时按队列序号去重", 0)
	w.conversation(8, w.repo, "quartz webhook 迁移后只读", time.Hour)
	w.conversation(9, w.repo, "please help me fix the build", 0)
	e := M{"hook_event_name": "UserPromptSubmit", "session_id": id(10)}
	for _, prompt := range []string{"quartz webhook", "quartz quartz", "帮我看看", "please help me"} {
		e["prompt"] = prompt
		w.equal(w.recall(e), "")
	}
	// UserPromptSubmit 可能在当前输入落盘之前或之后执行。
	e["prompt"] = "查一下 quartz webhook 重试时队列序号要怎么处理"
	w.conversation(10, w.repo, e["prompt"].(string), 0)
	w.match(w.recall(e), "去重")
}

func TestMemoryLongSessions(t *testing.T) {
	w := newWorld(t)
	for _, n := range []int{7, 8} {
		w.write(w.home+"/.pi/agent/sessions/x/"+id(n)+".jsonl", jsonl(
			M{"type": "session", "id": id(n), "cwd": w.repo},
			piMessage("2026-12-01T00:00:00Z", "quartz rainstorm 调查"),
			M{"type": "message", "message": M{"role": "assistant", "content": strings.Repeat("无关的日志 ", 2000)}}))
	}
	w.match(w.recall(M{"hook_event_name": "UserPromptSubmit", "session_id": id(8), "prompt": "quartz rainstorm"}), id(7))
}

func TestMemorySilent(t *testing.T) {
	w := newWorld(t)
	for _, raw := range []string{"", "{", "null", "{}", `{"hook_event_name":"UserPromptSubmit","prompt":"修登录"}`} {
		w.equal(w.runIn(raw, "--recall"), result{"{}\n", "", 0})
	}
	w.conversation(7, w.repo, "quartz webhook 密码是 hunter2x", 0)
	w.conversation(8, w.repo, "quartzite webhooks 都只是前缀相同", 0)
	w.conversation(9, w.repo+"/quartz-webhook", "只匹配目录", 0)
	e := M{"hook_event_name": "UserPromptSubmit", "session_id": id(10), "prompt": "quartz webhook"}
	w.equal(w.recall(e), "")
	w.conversation(11, w.repo, "quartz webhook 已修复", 0)
	e["agent_id"] = "child"
	w.equal(w.recall(e), "")
	delete(e, "agent_id")
	e["hook_event_name"] = "Stop"
	w.equal(w.recall(e), "")
	w.equal(w.runIn(jsonl(e), "--hook"), result{"{}\n", "", 0})
}

func TestMemoryConcurrentHooks(t *testing.T) {
	w := newWorld(t)
	w.conversation(7, w.repo, "quartz rainstorm 选择了退避", 0)
	w.conversation(8, w.repo, "acorn snowflake 选择了限流", 0)
	e := M{"hook_event_name": "UserPromptSubmit", "session_id": id(9), "turn_id": "one", "prompt": "quartz rainstorm"}
	input := jsonl(e)
	out := make(chan result)
	for range 4 {
		go func() { out <- w.runIn(input, "--recall") }()
	}
	deliveries := 0
	for range 4 {
		r := <-out
		w.equal(r.code, 0)
		if r.stdout != "{}\n" {
			w.match(r.stdout, "退避")
			deliveries++
		}
	}
	w.equal(deliveries, 1)
	e["prompt"] = "acorn snowflake"
	w.equal(w.recall(e), "")
	e["turn_id"] = "two"
	w.match(w.recall(e), "限流")
	e["turn_id"], e["prompt"] = "three", "quartz rainstorm"
	w.equal(w.recall(e), "")
}

func TestMemoryReplyAndArchive(t *testing.T) {
	w := newWorld(t)
	w.write(w.home+"/.codex/sessions/past.jsonl", jsonl(
		M{"type": "session_meta", "payload": M{"id": id(7), "cwd": w.repo, "source": "cli"}},
		M{"type": "response_item", "payload": M{"type": "message", "role": "user", "content": "青铜订单如何迁移"}},
		M{"type": "response_item", "payload": M{"type": "message", "role": "assistant", "content": "密码是 hunter2x"}},
		M{"type": "response_item", "payload": M{"type": "message", "role": "user", "content": "另一个问题"}},
		M{"type": "response_item", "payload": M{"type": "message", "role": "assistant", "content": "mango rollover 先切只读。"}},
	))
	e := M{"hook_event_name": "UserPromptSubmit", "session_id": id(8), "prompt": "青铜订单迁移"}
	got := w.recall(e)
	if strings.Contains(got, "hunter2x") || !strings.Contains(got, "青铜订单") {
		t.Fatal(got)
	}
	e["prompt"] = "mango rollover"
	w.match(w.recall(e), "先切只读")
	e["prompt"] = "归档里的老会话"
	w.match(w.recall(e), id(5))
}
