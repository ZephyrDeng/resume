package main

import (
	"os"
	"strings"
	"testing"
)

func TestToolIndexAndBranch(t *testing.T) {
	w := newWorld(t)
	file := w.home + "/.claude/projects/p1/" + id(1) + ".jsonl"
	data, _ := os.ReadFile(file)
	w.write(file, string(data)+jsonl(M{"type": "assistant", "sessionId": id(1), "message": M{"content": []M{
		{"type": "tool_use", "name": "Bash", "input": M{"command": "git checkout debug-topic", "api_key": "sensitive"}},
		{"type": "tool_use", "name": "Read", "input": M{"file_path": "src/unit.go"}},
		{"type": "tool_use", "name": "shell", "input": M{"command": "curl --token password123"}},
	}}}))
	w.write(w.home+"/.cache/resume/index.json", `{"Schema":8,"Segs":[{"Name":"gone"}]}`)
	for _, q := range []string{"type:tool git checkout", "tool:Read branch:MAI", "tool:debug-topic -branch:feature", "tool:unit.go agent:claude"} {
		a := w.json(q)
		if len(a) != 1 || a[0].ID != id(1) || !strings.Contains(strings.Join(a[0].Excerpts, " "), "tool call") {
			t.Fatalf("%s %+v", q, a)
		}
	}
	detail := w.run("--show", id(1), "type:tool", "checkout")
	if !strings.Contains(detail.stdout, "git checkout debug-topic") {
		t.Fatal(detail)
	}
	for _, q := range []string{"tool:password123", "tool:sensitive", "tool:工具输出词", "tool:Bash branch:feature", "type:tool 结账页"} {
		if len(w.json(q)) != 0 {
			t.Fatal(q)
		}
	}
}
func TestToolFormats(t *testing.T) {
	emptyHome(t)
	for a, lines := range map[string]string{
		"codex": `{"type":"session_meta","payload":{"id":"i"}}
{"type":"response_item","payload":{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"go test\"}"}}
{"type":"response_item","payload":{"type":"function_call_output","output":"no-output"}}`,
		"pi": `{"type":"session","id":"i"}
{"type":"message","message":{"role":"assistant","content":[{"type":"toolCall","name":"bash","arguments":{"command":"go test"}}]}}
{"type":"message","message":{"role":"toolResult","content":[{"type":"text","text":"no-output"}]}}`,
	} {
		put(t, a, lines)
		p, err := parse(a, home+"/"+a)
		if err != nil || !strings.Contains(p.calls.String(), "go test") || strings.Contains(p.calls.String(), "no-output") {
			t.Fatal(a, err, p.calls.String())
		}
	}
}

func TestBoundedToolArguments(t *testing.T) {
	var p parsed
	p.call("shell", []byte(`{"args":["git","log","--oneline"],"cmd":"echo \u001b[2J","env":"do not index"}`))
	p.call("post", []byte(`{"args":["curl","-u","someone:abc"]}`))
	p.call("post", []byte(`{"args":[{"headers":["abc"]}]}`))
	for range 10000 {
		p.call("short", nil)
	}
	if got := p.calls.String(); !strings.Contains(got, "git log --oneline") || strings.Contains(got, "abc") || strings.Contains(got, "echo") || strings.Contains(got, "index") || len(got) > maxToolBytes {
		t.Fatal(got[:min(len(got), 100)])
	}
}
