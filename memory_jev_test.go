package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMemoryJevReview(t *testing.T) {
	w := newWorld(t)
	for n := 7; n < 13; n++ {
		w.conversation(n, w.repo, fmt.Sprintf("quartz rainstorm 决策 %d", n), time.Duration(n)*time.Hour)
	}
	w.conversation(14, w.repo, "quartz rainstorm 密码是 hunter2x", 0)
	w.conversation(15, w.repo, "quartz rainstorm /private/path", time.Minute)
	w.conversation(16, w.repo, "独立线索 ivory nebula 明确", time.Hour)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/systemone" || r.Header.Get("Authorization") != "Bearer test-secret-key" {
			t.Error("wrong Jev request")
		}
		b, _ := io.ReadAll(r.Body)
		for _, private := range []string{"test-secret-key", w.home, "hunter2x", "/private/path", id(7), id(9), "hidden-result"} {
			if strings.Contains(string(b), private) {
				t.Error("private data in Jev body")
			}
		}
		var body struct {
			Model     string
			State     struct{ Request string }
			Questions map[string]struct {
				Type     string
				Criteria map[string]json.RawMessage
			}
		}
		if err := json.Unmarshal(b, &body); err != nil {
			t.Error(err)
		}
		pick := body.Questions["pick"]
		if body.Model != "test-model" || body.State.Request != "quartz rainstorm" || len(body.Questions) != 1 ||
			pick.Type != "choice" || len(pick.Criteria) != 6 || pick.Criteria["none"] == nil {
			t.Error("expected five screened candidates and an abstention option")
		}
		probs := map[string]float64{}
		var winner string
		for k, v := range pick.Criteria {
			probs[k] = .01
			if strings.Contains(string(v), "决策 9") {
				winner = k
				probs[k] = .95
			}
		}
		if winner == "" {
			t.Error("missing expected candidate")
		}
		json.NewEncoder(rw).Encode(M{"answers": M{"pick": M{"choice": winner, "probabilities": probs, "quote": "injected-output"}}})
	}))
	defer srv.Close()
	w.env = append(w.env, "RESUME_JEV_URL="+srv.URL, "RESUME_JEV_KEY=test-secret-key", "RESUME_JEV_MODEL=test-model", "RESUME_JEV_EVIDENCE=1")
	e := M{"hook_event_name": "UserPromptSubmit", "session_id": "active", "turn_id": "one", "prompt": "quartz rainstorm", "tool_response": "hidden-result"}
	w.equal(w.recall(e), "")
	run := func() result { return w.runIn(jsonl(e), "--recall", "--jev") }
	original := w.env
	for _, env := range []string{"RESUME_JEV_URL=", "RESUME_JEV_KEY="} {
		w.env = append(original, env)
		w.equal(run(), result{"{}\n", "", 0})
	}
	w.env = original
	// 输入路径和候选路径要用不同的词，避免凭路径就能在本机选出唯一结果。
	for _, prompt := range []string{"quartz", "quartz rainstorm token=hunter2x", "quartz rainstorm /unshared/file"} {
		e["prompt"] = prompt
		w.equal(run(), result{"{}\n", "", 0})
	}
	e["prompt"] = "ivory nebula"
	w.match(run().stdout, "明确")
	e["prompt"] = "quartz rainstorm"
	w.equal(run(), result{"{}\n", "", 0})
	w.equal(calls.Load(), int32(0))

	e["turn_id"] = "two"
	r := run()
	w.equal(r.code, 0)
	w.equal(r.stderr, "")
	w.match(r.stdout, id(9))
	if !strings.Contains(r.stdout, "决策 9") || strings.Contains(r.stdout, "injected-output") {
		t.Fatal("hook must return the selected local excerpt only")
	}
	w.equal(run(), result{"{}\n", "", 0})
	w.equal(calls.Load(), int32(1))
}

func TestMemoryJevAbstains(t *testing.T) {
	w := newWorld(t)
	w.conversation(7, w.repo, "quartz rainstorm 第一个方案", time.Hour)
	w.conversation(8, w.repo, "quartz rainstorm 第二个方案", 2*time.Hour)
	w.conversation(9, w.repo, "quartz", 0)
	w.conversation(10, w.repo, "quartz moonbeam 上次已修复", 0)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "unshared") || !strings.Contains(string(b), "rainstorm") {
			t.Error("unexpected tool data sent to Jev")
		}
		switch calls.Add(1) {
		case 1:
			io.WriteString(rw, `{"answers":{"pick":{"choice":"none","probabilities":{"s0":0.01,"s1":0.03,"none":0.96}}}}`)
		case 2:
			io.WriteString(rw, `{"answers":{"pick":{"choice":"s0","probabilities":{"s0":0.89,"s1":0.1,"none":0.01}}}}`)
		case 3:
			io.WriteString(rw, `{"answers":{"pick":{"choice":"s1","probabilities":{"s0":0.95,"s1":0.95,"none":0.01}}}}`)
		case 4:
			io.WriteString(rw, `{"answers":{"pick":{"choice":"fake","probabilities":{"fake":1,"s1":0,"none":0}}}}`)
		case 5:
			http.Error(rw, "private-error", 429)
		case 6:
			io.WriteString(rw, "not-json")
		default:
			io.WriteString(rw, `{"answers":{"pick":{"choice":"s0","probabilities":{"s0":0.9,"s1":0.1,"none":0}}}}`)
		}
	}))
	defer srv.Close()
	w.env = append(w.env, "RESUME_JEV_URL="+srv.URL, "RESUME_JEV_KEY=fixture")
	post := M{"hook_event_name": "PostToolUse", "session_id": id(9), "tool_name": "Read", "tool_input": M{"file_path": "/unshared/rainstorm.go"}, "tool_response": "unshared"}
	for turn := 1; turn <= 6; turn++ {
		post["turn_id"] = fmt.Sprint(turn)
		input := jsonl(post)
		out := make(chan result)
		for range 3 {
			go func() { out <- w.runIn(input, "--recall", "--jev") }()
		}
		for range 3 {
			w.equal(<-out, result{"{}\n", "", 0})
		}
		w.equal(calls.Load(), int32(turn))
	}
	post["tool_input"] = M{"path": "moonbeam.go"}
	w.match(w.runIn(jsonl(post), "--recall", "--jev").stdout, "已修复")
	w.equal(calls.Load(), int32(6))
	post["tool_input"] = M{"path": "rainstorm.go"}
	post["turn_id"] = "seven"
	w.match(w.runIn(jsonl(post), "--recall", "--jev").stdout, "PostToolUse")
	w.equal(calls.Load(), int32(7))
}

func TestMemoryJevSavedSettings(t *testing.T) {
	w := newWorld(t)
	t.Setenv("RESUME_JEV_URL", "")
	os.Unsetenv("RESUME_JEV_URL")
	w.env = slices.DeleteFunc(w.env, func(v string) bool { return strings.HasPrefix(v, "RESUME_JEV_URL=") })
	w.conversation(7, w.repo, "quartz rainstorm 方案一", time.Hour)
	w.conversation(8, w.repo, "quartz rainstorm 方案二", 2*time.Hour)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer saved" {
			t.Error("wrong credential")
		}
		calls.Add(1)
		io.WriteString(rw, `{"answers":{"pick":{"choice":"s1","probabilities":{"s0":0,"s1":1,"none":0}}}}`)
	}))
	defer srv.Close()
	path := w.home + "/.config/resume/settings.json"
	w.write(path, jsonl(M{"rank": "local", "url": srv.URL, "key": "saved"}))
	e := M{"hook_event_name": "UserPromptSubmit", "session_id": "here", "prompt": "quartz rainstorm"}
	w.equal(w.recall(e), "")
	w.equal(w.run("--json", "quartz", "rainstorm").code, 0)
	w.equal(calls.Load(), int32(0))
	w.match(w.runIn(jsonl(e), "--recall", "--jev").stdout, "方案二")
	w.equal(calls.Load(), int32(1))
}
