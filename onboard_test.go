package main

import (
	"encoding/json"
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

func TestOnboardJSON(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.env = append(w.env, "RESUME_JEV_URL=https://private.example", "RESUME_JEV_KEY=private-key", "RESUME_SUGGEST=local")
	type feature struct {
		Code, State, Next string
		Set               []string
	}
	type status struct {
		Features map[string]feature
		Saved    map[string]string
		Skills   map[string]bool
		Commands map[string][]string
	}
	check := func(args ...string) status {
		t.Helper()
		r := w.run(append([]string{"onboard"}, args...)...)
		var got status
		if r.code != 0 || json.Unmarshal([]byte(r.stdout), &got) != nil || strings.Contains(r.stdout, "private") || strings.Contains(r.stdout, w.home) {
			t.Fatal("expected a single redacted JSON status")
		}
		return got
	}
	before := check("--json")
	w.equal(before.Features["rank"].Code, "auto")
	w.equal(len(before.Features["suggest"].Set), 0)
	if !slices.Contains(before.Features["rank"].Set, "rank=manual") || exists(w.home+"/.config/resume/settings.json") {
		t.Fatal("expected read-only settings and actionable suggestions")
	}
	after := check("--json", "--set", "rank=manual")
	w.equal(after.Saved["rank"], "manual")
	w.equal(after.Features["rank"].Code, "manual")
	w.match(after.Features["rank"].Next, "Ctrl-R")
	w.equal(check("--set", "recap=claude", "--json").Skills["claude"], true)
	w.equal(check("--json").Skills["codex"], false)
	w.equal(check("--set", "recap=agy", "--json").Skills["agy"], true)
	w.equal(strings.Join(before.Commands["check"], " "), "resume onboard --json")
	w.equal(strings.Join(before.Commands["set"], " "), "resume onboard --set <value> --json")
	if exists(w.home + "/.cache/resume") {
		t.Fatal("agent setup should skip history indexing")
	}
}

func TestOnboard示例与取消(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.match(w.run("onboard").stdout, "resume onboard --week")
	out := w.pick("onboard", until+"回车打开本机搜索", "\x1b[C2", until+"C 退出并显示命令", "c")
	_, summary, ok := strings.Cut(out, "\x1b[?1049l")
	if !ok || !strings.Contains(summary, "resume date:yesterday") {
		t.Fatal("应把选中的命令留在终端")
	}
	if strings.Contains(out, "记录所在分支") || strings.Contains(out, "Pi 分支") {
		t.Fatal("首页应只显示常用项")
	}
	w.pick("onboard", until+"回车打开本机搜索", "2\x13", until+"为哪个助手设置总结功能", "3", until+"~/.claude/skills/resume-context/", "\x1b", until+"回顾项目保持原样", "q")
	w.pick("onboard", until+"回车打开本机搜索", "5\r2\r", until+"回车或 Esc 返回", "\r\x1b", "100ms", "3\r", until+"只在本机搜", "q")
	out = w.pick("onboard", until+"回车打开本机搜索", "3\r2", until+"用命令直接查找时只在本机排序", "\x1b", until+"搜索排序保持原样", "q")
	w.match(out, "搜索词和会话片段")
	w.pick("onboard", until+"回车打开本机搜索", "4\r3", until+"回车去设置排序", "\r", until+"请先选联网排序", "q")
	w.dir = w.home
	out = w.pick("onboard", until+"回车打开本机搜索", "2", until+"C 退出并显示命令", "c")
	w.match(out, "resume onboard --week")
	w.pick("onboard", until+"回车打开本机搜索", "2\r", until+"请进入项目的 Git 仓库", "4", until+"记不全关键词", "q")
	if exists(w.home+skillFile) || exists(w.home+"/.claude"+skillSuffix) || exists(w.home+"/.config/resume/settings.json") || exists(w.home+"/.cache/resume") {
		t.Fatal("查看用法和取消操作应保持只读")
	}
}

func TestOnboard直接搜索与项目清单(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.dir = w.repo
	w.conversation(7, w.repo, "排查本周订单白屏", time.Hour)
	w.conversation(8, w.repo, "上月订单问题", 30*24*time.Hour)
	w.conversation(9, w.home, "另一个目录的订单", time.Hour)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer srv.Close()
	w.env = append(w.env, "RESUME_JEV_URL="+srv.URL)
	for _, out := range []string{
		w.pick("onboard", until+"回车打开本机搜索", "2", until+"回车查看近 7 天", "\r", until+"排查本周订单白屏", "\x1b", "100ms", "\x1b[C", until+"为哪个助手设置总结功能", "q"),
		w.pick("onboard --week"),
	} {
		w.match(out, "排查本周订单白屏")
		if strings.Contains(out, "上月订单问题") || strings.Contains(out, "另一个目录的订单") {
			t.Fatal("清单应只显示本项目最近七天的会话")
		}
	}
	w.pick("onboard", until+"回车打开本机搜索", "\r订单 白屏", until+"排查本周订单白屏", "\x12", "500ms", "\x1b", "100ms", "3\r", until+"测试 Jev 排序", "q")
	w.conversation(10, w.repo, "排查本周退款", 2*time.Hour)
	out := w.pick("onboard", until+"回车打开本机搜索", "2\r", until+"本项目近 7 天的会话",
		"\x1b[C排查本周\x1b[D\x1b[B", until+"2/2", "\x13", until+"Esc 返回原清单", "\x1b", "100ms",
		"位置", until+"排查本位置周", "\x1b", "100ms", "q")
	_, back, ok := strings.Cut(out, "Esc 返回原清单")
	if !ok || !strings.Contains(back, "2/2") || !strings.Contains(back, "排查本周退款") {
		t.Fatal("返回清单应保留筛选、选中项和光标")
	}
	out = w.pick("onboard", until+"回车打开本机搜索", "2\r排查本周\x1b[B", until+"2/2",
		"\x13\r", "100ms", "\x13", "2\r", until+"已安装。按 Q", "\x1b", "100ms", "\x13", until+"Codex 或 Pi · 已安装", "2\r", "100ms", "\x1b", "100ms", "q")
	if strings.Count(out, "2/2") < 4 || !exists(w.home+skillFile) {
		t.Fatal("安装后与查看已安装助手后都应返回原清单")
	}
	out = w.pick("onboard", until+"回车打开本机搜索", "\x1b[C2", until+"回车按示例搜索", "\r", until+"❯", "\x1b", "100ms", "c")
	w.match(out, "在终端运行：")
	_, picker, _ := strings.Cut(out, "❯")
	w.match(picker, "date:yesterday")
	w.equal(calls.Load(), int32(0))
}

func TestOnboardAgentIcons(t *testing.T) {
	w := newWorld(t)
	w.dir = w.repo
	w.conversation(7, w.repo, "图标测试", time.Hour)
	w.env = append(w.env, "LANG=zh_CN.UTF-8", "TERM_PROGRAM=rex", "TMUX=", "STY=", "WEZTERM_EXECUTABLE=", "RESUME_ASCII=0")
	const ack = "\x1b_Gi=5471;OK\x1b\\"
	out := w.pick("onboard", until+"回车打开本机搜索", ack, "\r", until+"图标测试", "\x1b", "100ms",
		"2\r", until+"本项目近 7 天", "\x13", until+"为哪个助手设置总结功能", "\x1b", "100ms", "\x1b", "100ms", "q")
	if strings.Count(out, kittyQuery) != 1 || strings.Count(out, "\x1b_Ga=t,") != len(agents) {
		t.Fatal("同一终端只应检测和上传一次图标")
	}
	search, week, _ := strings.Cut(out, "本项目近 7 天")
	week, settings, _ := strings.Cut(week, "为哪个助手设置总结功能")
	settings, back, _ := strings.Cut(settings, "本项目近 7 天")
	for name, page := range map[string]string{"搜索": search, "清单": week, "总结设置": settings, "返回清单": back} {
		if !strings.Contains(page, "\x1b_Ga=p,") {
			t.Errorf("%s缺少图标", name)
		}
	}
	w.env = append(w.env, "TERM_PROGRAM=iTerm.app")
	out = w.pick("onboard", until+"回车打开本机搜索", "2\x13", until+"Codex 或 Pi", "q")
	inline := agentIcons(nil)
	for _, id := range []string{"codex", "pi", "claude", "agy"} {
		if !strings.Contains(out, inline[id]) {
			t.Errorf("总结设置缺少 %s 内联图标", id)
		}
	}
	w.env = append(w.env, "TERM_PROGRAM=rex", "TMUX=test")
	out = w.pick("onboard", until+"回车打开本机搜索", "\r", until+"图标测试", "\x1b", "100ms", "q")
	if strings.Contains(out, "\x1b_G") || !strings.Contains(out, (theme{}).badge("pi")) {
		t.Fatal("纯文字终端应使用普通搜索的标记")
	}
	w.env = append(w.env, "RESUME_ASCII=1", "TMUX=")
	out = w.pick("onboard", until+"回车打开本机搜索", "2\r", until+"图标测试", "\x13", until+"Codex 或 Pi", "q")
	if strings.Contains(out, "\x1b_G") || strings.Contains(out, "⡯⢣") {
		t.Fatal("ASCII 模式应只显示文字")
	}
}

func TestOnboard窄屏预览(t *testing.T) {
	p := parsed{prompts: []string{"登录白屏"}, replies: []string{"已修复"}, mine: []bool{true, false}}
	s := &session{agent: "pi", cwd: ".", title: p.prompts[0], prompts: p.prompts[0], replies: p.replies[0], turns: p.turns()}
	u := ui{screen: &screen{w: 54, h: 12}, guide: &query{}, found: []*session{s, s}, counts: map[string]int{"pi": 3}, present: map[string]bool{}}
	if !strings.Contains(u.tabs(54), "输入即筛选，回车恢复会话") || !strings.Contains(u.tabs(54), "本机搜索  1/2") || strings.Contains(u.chips(54), "pi 3") {
		t.Fatal("应显示筛选结果数")
	}
	_, y := u.previewAt()
	u.icons = map[string]string{"pi": "pi-icon"}
	lines := u.preview(52, u.h-y-2, []string{"登录"})
	if len(lines) < 2 || strings.Contains(lines[0], "pi-icon") || !strings.Contains(lines[1], "pi-icon") {
		t.Fatal("对话中的图标应在助手回复旁")
	}
	preview := strings.Join(lines, "\n")
	if strings.Count(preview, "登录") != 1 || !strings.Contains(preview, "已修复") {
		t.Fatal(preview)
	}
}

func TestOnboard检查本机模型(t *testing.T) {
	// The 500 ms local probe includes starting the fake curl process.
	w := newWorld(t)
	bin := w.home + "/bin"
	w.env = append(w.env, "PATH="+bin+":"+fakes+":/usr/bin:/bin")
	w.write(bin+"/curl", `#!/bin/sh
echo "$*" >> "$HOME/calls"
exit 1
`)
	out := w.pick("onboard", until+"回车打开本机搜索", "4\r2\r", until+"已保存：输入联想", "\rr", until+"已重新检查", "q")
	_, summary, ok := strings.Cut(out, "\x1b[?1049l")
	if !ok || !strings.Contains(summary, "暂用历史和收藏") || strings.Contains(summary, "ollama pull") {
		t.Fatal("退出只保留结果和下一步")
	}
	w.match(out, "本机检查：Ollama · (未检测到安装|已安装，服务未连接)")
	w.match(out, "首选 Ollama · (未检测到安装|已安装，服务未连接)，暂用历史和收藏")
	w.match(w.run("onboard").stdout, "首选 Ollama · (未检测到安装|已安装，服务未连接)，暂用历史和收藏")
	saved, _, _ := strings.Cut(out, "回车重新检查")
	if strings.Contains(saved, "ollama pull") || !strings.Contains(out, "ollama pull "+localGemma) {
		t.Fatal("离线时只在选项详情中显示备用下载命令")
	}
	w.match(out, "用历史和收藏  · 正在使用")
	w.match(out, "用本机模型补全（Ollama）  · 已选，尚未生效")
	w.match(out, "按 R 重新检查")
	w.match(summary, "运行 resume onboard，选 4 后按 R")
	if strings.Contains(summary, "--json") {
		t.Fatal("给人的退出提示应该引导回交互界面")
	}
	status := w.run("onboard", "--json").stdout
	w.match(status, `"code":"offline"`)
	w.match(status, `"ollama_installation":"(app|cli|not_found)"`)
	w.write(bin+"/ollama", "#!/bin/sh\nexit 1\n")
	installed := w.run("onboard", "--json").stdout
	w.match(installed, `"ollama_cli_found":true,"ollama_installation":"cli"`)
	w.match(installed, "已安装，服务未连接")
	w.match(installed, "ollama serve")
	w.match(status, "运行 resume onboard --json 重新检查连接")
	w.match(status, `"model":"gemma4:e4b","fallback":"local","effective":"local"`)
	for _, test := range []struct{ models, want string }{
		{`[]`, "缺少模型"},
		{`[{"name":"gemma4:e4b-cloud"}]`, "缺少模型"},
		{`[{"name":"gemma4:e4b"}]`, "已找到模型"},
	} {
		w.write(bin+"/curl", "#!/bin/sh\necho \"$*\" >> \"$HOME/calls\"\necho '{\"models\":"+test.models+"}'\n")
		status := w.run("onboard", "--json").stdout
		w.match(status, "Ollama · "+test.want)
		if test.want == "缺少模型" {
			w.match(status, "ollama pull gemma4:e4b")
			w.match(status, `"effective":"local"`)
		} else {
			w.match(status, `"effective":"gemma4"`)
		}
	}
	w.pick("onboard", until+"回车打开本机搜索", "4\r", until+"回车重新检查", "\r", until+"已重新检查", "q")
	calls, err := os.ReadFile(w.home + "/calls")
	if err != nil || strings.Count(string(calls), "\n") != 11 {
		t.Fatalf("unexpected checks: %s %v", calls, err)
	}
	for line := range strings.Lines(string(calls)) {
		if !strings.Contains(line, "--noproxy *") || !strings.HasSuffix(line, "http://127.0.0.1:11434/api/tags\n") || strings.Contains(line, "--data") {
			t.Fatal(line)
		}
	}
}

func TestOnboard仅主动测试时发送示例(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || !strings.Contains(string(body), "调整按钮颜色") || strings.Contains(string(body), w.home) || strings.Contains(string(body), "订单") {
			t.Error("expected only synthetic conversations")
		}
		if calls.Add(1) == 1 {
			http.Error(rw, "private-error", 401)
			return
		}
		io.WriteString(rw, `{"answers":{"pick":{"probabilities":{"s0":1}}}}`)
	}))
	defer srv.Close()
	w.env = append(w.env, "RESUME_JEV_URL="+srv.URL)
	w.pick("onboard", until+"找回对话，接着聊", "3\r4", until+"回车发送测试", "\x1b", until+"搜索排序保持原样", "q")
	w.equal(calls.Load(), int32(0))
	out := w.pick("onboard", until+"找回对话，接着聊", "3\r4\r", until+"测试失败", "\r4\r", until+"测试通过", "q")
	w.equal(calls.Load(), int32(2))
	if strings.Contains(out, "private-error") || exists(w.home+"/.cache/resume") || exists(w.home+"/.config/resume/settings.json") {
		t.Fatal("测试连接应隐藏原始服务响应，保留设置并跳过索引")
	}
}

func TestOnboard新服务和本地开关(t *testing.T) {
	w := newWorld(t)
	// An empty URL explicitly disables Jev. Simulate a clean first run instead.
	t.Setenv("RESUME_JEV_URL", "")
	os.Unsetenv("RESUME_JEV_URL")
	w.env = slices.DeleteFunc(w.env, func(s string) bool { return strings.HasPrefix(s, "RESUME_JEV_URL=") })
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-private-key" {
			t.Error("missing configured credential")
		}
		requests.Add(1)
		rw.Write([]byte(`{"answers":{"pick":{"probabilities":{"s0":1}}}}`))
	}))
	defer srv.Close()
	out := w.pick("onboard", until+"找回对话，接着聊", "3\r2\r", until+"Jev 服务地址", srv.URL+"\r", until+"密钥（免密", "test-private-key\r", until+"已保存：搜索排序", "q")
	w.match(out, "按 Ctrl-R 才联网排序 · 1/2")
	w.match(out, "按 Ctrl-R 才联网排序 · 2/2")
	if strings.Contains(out, "test-private-key") || requests.Load() != 0 {
		t.Fatal("引导不应显示密钥或请求服务")
	}
	w.match(w.run("onboard").stdout, "按 Ctrl-R 排序")
	w.equal(w.run("--json", "订单", "修登录").code, 0)
	w.equal(w.run("订单", "修登录").code, 0)
	w.equal(requests.Load(), int32(0))
	w.pick("订单 修登录", until+"订单", "400ms", "\x12", until+"已由 Jev 重排", "\x1b")
	w.equal(requests.Swap(0), int32(1))
	w.equal(w.run("onboard", "--set", "rank=auto").code, 0)
	w.equal(w.run("--json", "订单", "修登录").code, 0)
	w.equal(requests.Load(), int32(1))
	old := w.env
	w.env = append(old, "RESUME_JEV_DELAY=manual")
	w.match(w.run("onboard").stdout, "列表手动，脚本自动")
	w.equal(w.run("--json", "订单", "修登录").code, 0)
	w.equal(requests.Swap(0), int32(2))
	w.env = append(old, "RESUME_JEV_URL=")
	w.equal(w.run("--json", "订单", "修登录").code, 0)
	w.equal(requests.Load(), int32(0))
	w.env = old
	w.equal(w.run("onboard", "--set", "rank=local").code, 0)
	w.equal(w.run("--json", "订单", "修登录").code, 0)
	w.equal(requests.Load(), int32(0))
}

func TestOnboard按助手安装回顾技能(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	claude := w.home + "/claude-profile"
	w.env = append(w.env, "CLAUDE_CONFIG_DIR="+claude)
	w.write(w.home+skillFile, "user-managed")
	out := w.pick("onboard", until+"回车打开本机搜索", "2\x1b[C", until+"Codex 或 Pi · 已安装", "3",
		until+"$CLAUDE_CONFIG_DIR/skills/resume-context/", "\r", until+"已保存：回顾项目", "q")
	w.match(out, askRecap)
	for file, want := range map[string]string{claude + skillSuffix: skill, w.home + skillFile: "user-managed"} {
		if b, err := os.ReadFile(file); err != nil || string(b) != want {
			t.Fatalf("unexpected skill: %s", file)
		}
	}
	w.pick("onboard", until+"回车打开本机搜索", "2\x1b[C", until+"Claude Code · 已安装", "3\r", until+askRecap, "q")
}

func TestOnboard安装和归档(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.env = append(w.env, "PI_CODING_AGENT_DIR="+w.home+"/.pi/agent", "RESUME_ARCHIVE=")
	hooks := w.home + "/.gemini/config/hooks.json"
	w.write(hooks, `{"existing":{"keep":true}}`)
	out := w.pick("onboard", until+"回车打开本机搜索",
		"2\x1b[C2\r", until+"已保存：回顾项目", "5\r\r\r", until+"归档目录（包含 MANIFEST.tsv）",
		"~/archive\r", until+"已保存：归档会话", "q")
	w.match(out, "归档会话：已找到归档清单")
	w.match(out, "回顾项目：近 7 天的会话 · 已找到回顾技能")
	for _, action := range []string{"recap=install", "pi=install", "agy=install", "agy=install", "archive=~/archive"} {
		if r := w.run("onboard", "--set", action); r.code != 0 {
			t.Fatalf("%s: %s", action, r.stderr)
		}
	}
	w.match(w.run("归档里的老会话").stdout, id(5))
	w.equal(w.run("onboard", "--set", "archive=/missing").code, 1)
	w.match(w.run("onboard").stdout, "已找到归档清单")
	w.equal(w.run("onboard", "--set", "archive=off").code, 0)
	w.match(w.run("归档里的老会话").stdout, "没有匹配")
	var cfg map[string]any
	if readJSON(hooks, &cfg) != nil || cfg["existing"] == nil || cfg["resume"] == nil {
		t.Fatal("expected both existing and new hooks")
	}
	for file, want := range map[string]string{skillFile: skill, "/.pi/agent/extensions/resume.ts": piHook} {
		if b, err := os.ReadFile(w.home + file); err != nil || string(b) != want {
			t.Fatalf("missing bundled file: %s", file)
		}
	}
	w.write(w.home+skillFile, "mine")
	w.equal(w.run("onboard", "--set", "recap=install").code, 0)
	if b, _ := os.ReadFile(w.home + skillFile); string(b) != "mine" {
		t.Fatal("replaced a user-managed skill")
	}
}

func TestOnboard保留已有配置(t *testing.T) {
	emptyHome(t)
	cfg := settings{Rank: "local"}
	if err := cfg.save(settings{}); err != nil {
		t.Fatal(err)
	}
	if err := (settings{Suggest: "gemma4"}).save(settings{}); err == nil {
		t.Fatal("stale write")
	}
	if got, err := readSettings(); err != nil || got != cfg {
		t.Fatal("lost concurrent edit")
	}
	if err := installAgyHook(); err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{"file:///tmp/test", "https://me:secret@host", "http://example.com", "https://example.com?key=x"} {
		if (settings{URL: addr}).validate() == nil {
			t.Fatal("accepted unsafe service address")
		}
	}
	t.Setenv("RESUME_JEV_URL", "https://other.example")
	t.Setenv("RESUME_JEV_KEY", "")
	if _, key := (settings{URL: "https://original.example", Key: "private"}).service(); key != "" {
		t.Fatal("forwarded a file credential to another host")
	}
}

func TestOnboardJevKey(t *testing.T) {
	w := newWorld(t)
	// 模拟没有终端地址覆盖的新安装。
	t.Setenv("RESUME_JEV_URL", "")
	os.Unsetenv("RESUME_JEV_URL")
	w.env = slices.DeleteFunc(w.env, func(s string) bool { return strings.HasPrefix(s, "RESUME_JEV_URL=") })
	const token = "jv_live_test_only_12345"
	path := w.home + "/.config/resume/settings.json"
	status := func(source string, configured, key bool) {
		t.Helper()
		r := w.run("onboard", "--json")
		var s struct {
			Source     string `json:"jev_source"`
			Configured bool   `json:"jev_configured"`
			Key        bool   `json:"jev_key_configured"`
		}
		if r.code != 0 || json.Unmarshal([]byte(r.stdout), &s) != nil || s.Source != source || s.Configured != configured || s.Key != key ||
			strings.Contains(r.stdout+r.stderr, token) || strings.Contains(r.stdout, "typesafe.ai") {
			t.Fatal("expected a redacted status distinguishing endpoint and token")
		}
	}
	status("none", false, false)
	w.equal(w.runIn(token, "onboard", "--jev-key").code, 1)
	w.pick("onboard --jev-key", until+"Jev API token", "\x1b")
	if exists(path) {
		t.Fatal("cancelled or non-interactive setup wrote settings")
	}
	out := w.pick("onboard --jev-key", until+"Jev API token", token+"\r")
	w.match(out, "Jev 密钥已保存")
	if strings.Contains(out, token) {
		t.Fatal("token echoed to terminal")
	}
	var cfg settings
	if readJSON(path, &cfg) != nil || cfg.Key != token || cfg.URL != "https://api.typesafe.ai" || cfg.Rank != "local" {
		t.Fatal("token setup must keep normal searches local")
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("insecure settings permissions")
	}
	status("settings", true, true)
	w.pick("onboard --jev-key", until+"Jev API token", "\r")
	if readJSON(path, &cfg) != nil || cfg.Key != token {
		t.Fatal("empty input replaced the token")
	}
	w.write(path, jsonl(M{"url": "https://gateway.example", "key": token, "rank": "manual"}))
	w.match(w.run("onboard", "--jev-key").stderr, "已设置自定义地址")
	if readJSON(path, &cfg) != nil || cfg.URL != "https://gateway.example" || cfg.Rank != "manual" || cfg.Key != token {
		t.Fatal("custom service must be preserved")
	}
	w.env = append(w.env, "RESUME_JEV_URL=https://gateway.example")
	status("environment", true, false)
	w.equal(w.run("onboard", "--jev-key").code, 1)
	w.env = append(w.env, "RESUME_JEV_URL=", "RESUME_JEV_KEY="+token)
	status("environment", false, false)
	if exists(w.home + "/.cache/resume") {
		t.Fatal("setup should not read history")
	}
}

func TestBundledSkillGuidesJevSetup(t *testing.T) {
	w := newWorld(t)
	bundled := w.run("--skill").stdout
	for _, step := range []string{"帮我配置 Jev token", "resume onboard --jev-key", "jev_key_configured", "jev_source", "RESUME_JEV_URL", "RESUME_JEV_KEY", "隐藏输入框", "禁止在聊天中索取", "尚未联网验证", "resume --recall --jev", "每轮最多一次", "可能计费"} {
		if !strings.Contains(bundled, step) {
			t.Errorf("missing Jev guidance: %s", step)
		}
	}
	w.equal(w.run("onboard", "--set", "recap=shared", "--json").code, 0)
	if installed, err := os.ReadFile(w.home + skillFile); err != nil || string(installed) != bundled {
		t.Fatal("installed skill differs from --skill")
	}
}
