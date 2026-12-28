package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

// 用临时 HOME 端到端跑 CLI：测试程序带着 RESUME_CLI=1 重新执行自己，就是 resume 本身
func TestMain(m *testing.M) {
	if os.Getenv("RESUME_CLI") != "" {
		pretend()
		main()
		return
	}
	os.Exit(func() int {
		var err error
		if fakes, err = os.MkdirTemp("", "fakes"); err != nil {
			panic(err)
		}
		defer os.RemoveAll(fakes)
		// 假 rex 只记录参数；进程 4242 在它唯一的 pane 里
		scripts := map[string]string{"rex": `case "$1 $2" in
  "session ls") echo '{"sessions":[{"session_id":"session:s","label":"工作"}]}';;
  "block ls") echo '{"blocks":[{"block_id":"block:b"}]}';;
  "block call") [ "$3 $4" = "-s session:s" ] && echo '{"child":{"pid":4241},"foreground":{"pid":4242}}';;
  *) echo "$@" >> "$HOME/rex.log";;
esac`}
		for _, a := range []string{"claude", "codex", "pi", "agy"} { // 免得测试真的打开 agent
			scripts[a] = "echo 假的 " + a + ` "$@"`
		}
		for name, script := range scripts {
			if err := os.WriteFile(fakes+"/"+name, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
				panic(err)
			}
			exec.Command(fakes+"/"+name, "session", "ls").Run() // macOS 首次运行新脚本要做安全检查，一忙就超过问 rex 的 5 秒上限
		}
		return m.Run()
	}())
}

var fakes string // 放假命令的目录，所有测试共用

// 假的进程表：会话 1 正在 Rex 里跑，我们自己在另一个 pane（TERMINAL 指定别的终端，INSIDE 表示由会话 1 启动）
func pretend() {
	parent, app := 11, first(os.Getenv("TERMINAL"), "rex")
	if os.Getenv("INSIDE") != "" {
		parent = 4242
	}
	system = processes{
		all: func() []proc {
			return []proc{{pid: 10, name: "rex"}, {pid: 11, name: app}, {pid: 4242, ppid: 10, tty: "/dev/ttys042", name: "claude"}, {pid: os.Getpid(), ppid: parent, tty: "/dev/ttys001", name: "resume"}}
		},
		args: func(pid int) []string {
			if pid == 4242 {
				return []string{"claude", "--resume", id(1)}
			}
			return nil
		},
		cwd:   func(int) string { return "" },
		files: func(int) []string { return nil },
	}
}

type M = map[string]any

func id(n int) string { return fmt.Sprintf("0000000%d-0000-4000-8000-000000000000", n) }

type world struct {
	testing.TB
	home, repo, trees string
	dir               string // 在哪个目录打开选择器，空的是测试自己的目录
	env               []string
}

func (w *world) write(file string, data string) {
	w.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		w.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(data), 0o755); err != nil {
		w.Fatal(err)
	}
}

func jsonl(rows ...M) string {
	var b strings.Builder
	for _, r := range rows {
		json.NewEncoder(&b).Encode(r)
	}
	return b.String()
}

func (w *world) git(dir string, args ...string) string {
	w.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput()
	if err != nil {
		w.Fatalf("git %v: %s", args, out)
	}
	return strings.TrimSpace(string(out))
}

type result struct {
	stdout, stderr string
	code           int
}

func (w *world) runIn(stdin string, args ...string) result {
	w.Helper()
	var out, errOut strings.Builder
	c := exec.Command(os.Args[0], args...)
	c.Env, c.Stdin, c.Stdout, c.Stderr = append(os.Environ(), w.env...), strings.NewReader(stdin), &out, &errOut
	if err := c.Run(); c.ProcessState == nil {
		w.Fatal(err)
	}
	return result{out.String(), errOut.String(), c.ProcessState.ExitCode()}
}

func (w *world) run(args ...string) result { w.Helper(); return w.runIn("", args...) }

func (w *world) match(text, pattern string) {
	w.Helper()
	if !regexp.MustCompile(pattern).MatchString(text) {
		w.Errorf("应匹配 %q，实际：\n%s", pattern, text)
	}
}

func (w *world) equal(got, want any) {
	w.Helper()
	if got != want {
		w.Errorf("应为 %v，实际 %v", want, got)
	}
}

func (w *world) rexLog() string {
	b, _ := os.ReadFile(w.home + "/rex.log")
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	return lines[len(lines)-1]
}

func (w *world) claude(n int, cwd, text, branch, mode, entry string) {
	msg := func(content any) M { return M{"content": content} }
	w.write(fmt.Sprintf("%s/.claude/projects/p%d/%s.jsonl", w.home, n, id(n)), jsonl(
		M{"type": "permission-mode", "permissionMode": mode},
		M{"type": "user", "isMeta": true, "sessionId": id(n), "cwd": cwd, "message": msg("技能清单 注入噪声词")},
		M{"type": "user", "sessionId": id(n), "cwd": cwd, "gitBranch": branch, "entrypoint": entry, "timestamp": "2026-12-01T00:00:00Z",
			"message": msg("<system-reminder>注入噪声词</system-reminder>" + text)},
		M{"type": "user", "sessionId": id(n), "cwd": cwd, "message": msg([]M{{"type": "tool_result", "content": "工具输出词"}})},
		M{"type": "assistant", "sessionId": id(n), "cwd": cwd, "timestamp": "2026-12-01T00:01:00Z", "message": msg([]M{{"type": "text", "text": "回复里提到结账页"}})},
	))
}

func piMessage(at, text string) M {
	return M{"type": "message", "timestamp": at, "message": M{"role": "user", "content": []M{{"type": "text", "text": text}}}}
}

func newWorld(t testing.TB) *world {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &world{TB: t, home: home, repo: home + "/code/app", trees: home + "/code/.rex-worktrees/app/proj"}
	archive := home + "/archive"
	w.env = []string{"RESUME_CLI=1", "CODEX_HOME=", "CLAUDE_CONFIG_DIR=", "RESUME_AUTO_UPDATE=", "RESUME_SUGGEST=", "HOME=" + home, "RESUME_ARCHIVE=" + archive, "REX_BLOCK=block:me", "PATH=" + fakes + ":" + os.Getenv("PATH"),
		"RESUME_JEV_URL=", "RESUME_JEV_KEY=", "RESUME_JEV_MODEL=", "RESUME_JEV_DELAY="} // 测试不得用到开发者自己的配置
	os.MkdirAll(w.repo, 0o755)
	w.git(w.repo, "init", "-q", "-b", "main")
	w.git(w.repo, "commit", "-q", "--allow-empty", "-m", "x")
	w.git(w.repo, "branch", "feat/login-fix")
	w.git(w.repo, "branch", "feat/recorded")
	w.git(w.repo, "worktree", "add", "-q", "-b", "feat/lonely", w.trees+"/T9-lonely")

	w.claude(1, w.repo, "排查 100%_失败 的订单", "main", "bypassPermissions", "cli")
	w.claude(2, w.repo, "无头任务", "main", "default", "sdk-cli")
	w.claude(3, w.trees+"/T1-recorded", "记了分支的树", "feat/recorded", "default", "cli")
	w.write(home+"/.pi/agent/sessions/x/a.jsonl", jsonl(M{"type": "session", "id": id(4), "cwd": w.trees + "/T2-login-fix"}, piMessage("2026-12-02T00:00:00Z", "修登录")))
	w.write(archive+"/MANIFEST.tsv", "agent\n")
	z, _ := zstd.NewWriter(nil)
	w.write(archive+"/codex/2026/01/r.jsonl.zst", string(z.EncodeAll([]byte(jsonl(
		M{"type": "session_meta", "payload": M{"id": id(5), "cwd": home + "/gone", "source": "cli"}},
		M{"type": "response_item", "timestamp": "2026-01-01T00:00:00Z", "payload": M{"type": "message", "role": "user", "content": []M{{"type": "input_text", "text": "归档里的老会话"}}}},
	)), nil)))
	w.write(archive+"/codex/2026/01/._r.jsonl.zst", "exFAT 垃圾")
	agy := home + "/.gemini/antigravity-cli"
	w.write(agy+"/history.jsonl", jsonl(M{"conversationId": id(6), "workspace": w.repo, "display": "x"}))
	w.write(agy+"/brain/"+id(6)+"/.system_generated/logs/transcript.jsonl",
		jsonl(M{"type": "USER_INPUT", "created_at": "2026-12-03T00:00:00Z", "content": "<USER_REQUEST>\n画架构图\n</USER_REQUEST>"}))
	return w
}

func Test只命中真实对话_注入内容工具输出无头会话都不算(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, q := range []string{"注入噪声词", "工具输出词", "无头任务"} {
		w.match(w.run(q).stdout, "没有匹配")
	}
	w.match(w.run("结账页").stdout, id(1))
	w.match(w.run("结账页").stdout, "claude：…回复里提到结账页…")
	w.match(w.run("画架构图").stdout, id(6)+"  "+w.repo)
}

func Test标题路径全中的排第一_部分命中也能找到_通配符按字面匹配(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.match(w.run("订单", "100%_失败").stdout, id(1))
	w.match(strings.Split(w.run("修登录", "login-fix").stdout, "\n")[1], id(4))
	w.match(w.run("结账", "不存在的词").stdout, id(1))
	w.match(w.run("失_").stdout, "没有匹配")
}

func Test标注状态_没有会话的工作树也能找到(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.match(w.run("订单").stdout, "在跑")
	w.match(w.run("修登录").stdout, "目录已删")
	w.match(w.run("老会话").stdout, "归档")
	w.match(w.run("shell", "lonely").stdout, "工作树 .*feat/lonely")
}

func Test在跑的会话聚焦原pane(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.equal(w.run("-o", id(1)).code, 0)
	w.equal(w.rexLog(), "focus -s block:b block:b")
}

func Test目录已删时用记录的分支或目录名里的分支重建工作树(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, c := range []struct {
		n           int
		dir, branch string
	}{{3, "T1-recorded", "feat/recorded"}, {4, "T2-login-fix", "feat/login-fix"}} {
		r := w.run("-o", id(c.n))
		if r.code != 0 {
			t.Fatal(r.stderr)
		}
		w.equal(w.git(w.trees+"/"+c.dir, "branch", "--show-current"), c.branch)
		w.match(w.rexLog(), "-c "+w.trees+"/"+c.dir+" ")
	}
	// 目录被直接删掉、git 登记还在，也要能重建
	os.RemoveAll(w.trees + "/T1-recorded")
	if r := w.run("-o", id(3)); r.code != 0 {
		t.Fatal(r.stderr)
	}
	w.equal(w.git(w.trees+"/T1-recorded", "branch", "--show-current"), "feat/recorded")
}

func TestHook记下的提交能重建目录名和分支都对不上的工作树(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	tree := w.trees + "/T8-unrelated"
	w.git(w.repo, "worktree", "add", "-q", "--detach", tree)
	w.git(tree, "commit", "-q", "--allow-empty", "-m", "only here")
	sha := w.git(tree, "rev-parse", "HEAD")
	in, _ := json.Marshal(M{"conversationId": id(8), "workspacePaths": []string{tree}})
	w.equal(w.runIn(string(in), "--hook").stdout, "{}\n")
	w.write(w.home+"/.pi/agent/sessions/x/h.jsonl", jsonl(M{"type": "session", "id": id(8), "cwd": tree},
		piMessage("2026-12-04T00:00:00Z", "[Orca: 自动说明噪声]\n<<<\n数据块噪声\n>>>\n\n真人的话")))
	w.git(w.repo, "worktree", "remove", tree)
	w.match(w.run("自动说明噪声").stdout, "没有匹配")
	w.match(w.run("数据块噪声").stdout, "没有匹配")
	w.match(w.run("真人的话").stdout, id(8))
	if r := w.run("-o", id(8)); r.code != 0 {
		t.Fatal(r.stderr)
	}
	w.equal(w.git(tree, "rev-parse", "HEAD"), sha)
}

func TestHook收到坏输入也不报错(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.equal(w.runIn("不是 JSON", "--hook"), result{"{}\n", "", 0})
}

func Test归档会话拷回本机_目录无从重建时退到家目录(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := w.run("-o", id(5))
	if r.code != 0 {
		t.Fatal(r.stderr)
	}
	copied, _ := os.Stat(w.home + "/.codex/sessions/2026/01/r.jsonl.zst")
	source, _ := os.Stat(w.home + "/archive/codex/2026/01/r.jsonl.zst")
	if copied == nil || !copied.ModTime().Equal(source.ModTime()) || copied.Size() != source.Size() {
		t.Error("没有原样拷回")
	}
	w.match(r.stderr, "改在")
	w.match(w.rexLog(), "-c "+w.home+" .*codex resume "+id(5))
	w.equal(strings.Count(w.run("老会话").stdout, id(5)), 1)
}

func Test新增内容能找到_删掉的会话随之消失(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	f := w.home + "/.pi/agent/sessions/x/a.jsonl"
	w.run("修登录")
	old, _ := os.ReadFile(f)
	w.write(f, string(old)+jsonl(piMessage("2026-12-05T00:00:00Z", "追加的话题")))
	w.match(w.run("追加的话题").stdout, id(4))
	os.Remove(f)
	w.match(w.run("追加的话题").stdout, "没有匹配")
}

func TestID不存在时报错退出(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := w.run("-o", "ffff")
	w.equal(r.code, 1)
	w.match(r.stderr, "没有这个会话")
}

func TestJev重排_失败时沿用本地排序(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.write(w.home+"/.pi/agent/sessions/x/b.jsonl", jsonl(M{"type": "session", "id": id(7), "cwd": w.repo},
		piMessage("2026-12-06T00:00:00Z", "登录 页面 改版，token=abcdef123456 别外传")))
	w.write(w.home+"/.pi/agent/sessions/x/c.jsonl", jsonl(M{"type": "session", "id": id(9), "cwd": w.repo},
		piMessage("2026-12-05T00:00:00Z", "登录 页面 报错")))
	var body string
	var mu sync.Mutex
	calls, status := 0, 200
	locked := func(f func()) { mu.Lock(); defer mu.Unlock(); f() }
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		body, calls = r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(b), calls+1
		rw.WriteHeader(status)
		// 把本地第二名判为最像
		io.WriteString(rw, `{"answers":{"pick":{"probabilities":{"s0":0.1,"s1":0.8}}}}`)
	}))
	defer srv.Close()
	first := w.run("登录", "页面")
	local := first.stdout
	w.equal(first.stderr, "") // 没配置就不联网，也不提它
	w.env = append(w.env, "RESUME_JEV_URL="+srv.URL+"/", "RESUME_JEV_KEY=k1", "RESUME_JEV_MODEL=m1")

	w.match(strings.Split(local, "\n")[1], id(7))
	r := w.run("登录", "页面")
	w.match(strings.Split(r.stdout, "\n")[1], id(9))
	w.equal(r.stderr, "")
	locked(func() {
		w.match(body, `^/v1/systemone Bearer k1 .*"model":"m1"`)
		w.match(body, "token=<redacted>|token=\\\\u003credacted")
		if strings.Contains(body, "abcdef123456") {
			t.Error("密钥发出去了")
		}
	})
	w.run("登录")
	w.run("登录", "agent:pi")
	locked(func() {
		w.equal(calls, 1) // 单个词不调用，筛选条件不算词
		status = 429
	})
	r = w.run("登录", "页面")
	w.equal(r.stdout, local)
	w.match(r.stderr, "Jev 不可用.*429")
}

func Test脱敏(t *testing.T) {
	long := strings.Repeat("a1B2", 12)
	for in, want := range map[string]string{
		"用 sk-abcdefgh12345678 调":           "用 <redacted> 调",
		"密码是 hunter2x，记住":                   "密码是 <redacted>，记住",
		"密码：hunter2x":                       "密码：<redacted>",
		`"api_key": "abc123def"`:            `"api_key": "<redacted>`,
		"Authorization: Bearer abc.def.ghi": "Authorization: Bearer <redacted>",
		"postgres://u:pw@h/db":              "postgres<redacted>h/db",
		"串 " + long:                         "串 <redacted>",
		"token 用量统计 和 secret 管理":            "token 用量统计 和 secret 管理",
	} {
		if got := redact(in, 0, len(in)); got != want {
			t.Errorf("%s → %s，应为 %s", in, got, want)
		}
	}
	// 截取窗口落在密钥中间，也要认出来
	if got := redact("x "+long+" 完", 20, len("x "+long+" 完")); got != "<redacted> 完" {
		t.Errorf("窗口切开的密钥没抹掉：%s", got)
	}
}

// 屏幕上出现过的全部内容
type output struct {
	sync.Mutex
	all bytes.Buffer
}

func (s *output) Write(b []byte) (int, error) {
	s.Lock()
	defer s.Unlock()
	return s.all.Write(b)
}

func (s *output) shows(text string) bool {
	s.Lock()
	defer s.Unlock()
	return bytes.Contains(s.all.Bytes(), []byte(text))
}

const until = "等到屏幕上有："

// 在伪终端里打开选择器，依次执行每一步：until 开头的是等屏幕上出现后面的文字，200ms 这样的是等一会儿，其余是按键
func (w *world) pick(query string, steps ...string) string {
	w.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	inTerminal := `stty rows 40 cols 120; exec "$0" ` + query
	args := []string{"-q", "/dev/null", "/bin/sh", "-c", inTerminal, os.Args[0]}
	if runtime.GOOS == "linux" {
		args = []string{"-q", "-c", strings.ReplaceAll(inTerminal, "$0", os.Args[0]), "/dev/null"}
	}
	c := exec.CommandContext(ctx, "script", args...)
	c.Dir = w.dir
	var out output
	c.Stdout, c.Stderr = &out, &out
	env := slices.DeleteFunc(os.Environ(), func(s string) bool { return strings.HasPrefix(s, "NO_COLOR=") })
	c.Env, c.WaitDelay = append(append(env, w.env...), "TERM=xterm-256color", "SHELL=/bin/sh"), time.Second
	keys, err := c.StdinPipe()
	if err != nil {
		w.Fatal(err)
	}
	done, missed := make(chan struct{}), ""
	go func() {
		defer close(done)
		for _, step := range steps {
			if text, wait := strings.CutPrefix(step, until); wait {
				for !out.shows(text) {
					if ctx.Err() != nil {
						missed = text
						return
					}
					time.Sleep(20 * time.Millisecond)
				}
			} else if d, err := time.ParseDuration(step); err == nil {
				time.Sleep(d)
			} else {
				io.WriteString(keys, step)
			}
		}
	}()
	c.Run()
	cancel()
	if <-done; missed != "" {
		w.Errorf("屏幕上一直没有出现「%s」", missed)
	}
	return out.all.String()
}

func Test选择器打开就有列表_选中即恢复(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.run() // 先建好索引
	w.match(w.pick("画架构图", until+"画架构图", "\r"), "假的 agy --conversation "+id(6))
	w.match(w.pick("", until+"● ", "订单", until+"排查 100%_失败", "\r"), "正在跑，已切到 Rex「工作」")
}

func Test选择器先列当前项目(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.dir = w.home + "/code/other"
	os.MkdirAll(w.dir, 0o755)
	w.git(w.dir, "init", "-q", "-b", "main")
	w.claude(7, w.dir, "别的项目 共同词", "main", "default", "cli")
	w.write(w.home+"/.pi/agent/sessions/x/b.jsonl", jsonl(M{"type": "session", "id": id(8), "cwd": w.repo}, piMessage("2026-12-04T00:00:00Z", "共同词 结账页")))
	w.run()
	out := w.pick("", until+"画架构图", "\r")
	w.match(out, "假的 claude --resume "+id(7))
	w.match(out, `;1;38;5;75mother`) // 当前项目的目录名突出，别的项目是灰的
	w.match(out, `\[0;38;5;244mapp`)
	w.match(w.pick("共同词", until+"结账页", "\r"), "假的 claude --resume "+id(7))
	w.match(w.pick("结账页", until+"别的项目", "\r"), "假的 pi --session .*/b.jsonl") // 标题命中仍排在回复命中前面
	w.match(strings.Split(w.run("共同词").stdout, "\n")[1], id(8))              // 重定向的输出不受所在目录影响
}

func Test判断是不是当前项目(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	far := w.home + "/elsewhere/tree"
	w.git(w.repo, "worktree", "add", "-q", "-b", "far", far)
	for _, from := range []string{w.repo, far, w.trees + "/T9-lonely"} {
		in := projectAt(from)
		for _, d := range []string{w.repo, w.repo + "/sub", far, w.trees + "/T2-deleted", w.home + "/orca/workspaces/app/x"} {
			if !in(d) {
				t.Errorf("从 %s 看，%s 应属于当前项目", from, d)
			}
		}
		for _, d := range []string{w.repo + "-other", w.home + "/code", w.home + "/orca/workspaces/other/x"} {
			if in(d) {
				t.Errorf("从 %s 看，%s 不属于当前项目", from, d)
			}
		}
	}
	if projectAt(home) != nil || projectAt("/") != nil {
		t.Error("家目录和根目录不算项目")
	}
}

func Test首次运行边建索引边显示(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.match(w.pick("", until+"画架构图", "画架构图", until+id(6), "\r"), "假的 agy --conversation "+id(6))
}

func Test选择器里切到工作树再进会话(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.run()
	const views, enter = "\x14", "\r"
	out := w.pick("", until+"工作树 4", views, until+"T9-lonely", "T1-recorded", until+"目录已删", enter, until+"Esc 返回", until+"记了分支的树", enter)
	w.match(out, "已重建工作树 .*T1-recorded")
	w.match(out, "假的 claude --resume "+id(3))
	w.match(w.pick("", until+"工作树 4", views, "lonely", until+"无会话", "\x0f", until+"已在 Rex 恢复", "\x1b"), "已在 Rex 恢复：T9-lonely")
	w.match(w.rexLog(), "-c "+w.trees+"/T9-lonely .*sh -l")
}

func Test在新窗口恢复后留在选择器(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.run()
	const inWindow, erase, quit = "\x0f", "\x15", "\x1b"
	opened := func() int {
		b, _ := os.ReadFile(w.home + "/rex.log")
		return strings.Count(string(b), "window new")
	}
	// 连发的 Ctrl-O 只开一次；接着搜、接着开；在跑的切过去
	out := w.pick("画架构图", until+"画架构图", inWindow+inWindow+inWindow, until+"已在 Rex 恢复：画架构图",
		erase+"修登录", until+"T2-login-fix", inWindow, until+"已在 Rex 恢复：修登录",
		erase+"订单", until+"排查 100%_失败", inWindow, until+"正在跑，已切到 Rex「工作」", quit)
	w.equal(opened(), 2)
	w.equal(exists(w.trees+"/T2-login-fix"), true)
	if strings.Contains(out, "假的 ") {
		t.Error("不应在当前终端恢复")
	}
	// 多选也留下
	w.pick("", until+"画架构图", "\t\t", until+"已选 2 个", inWindow, until+"已恢复 2 个会话", quit)
	w.equal(opened(), 4)
	// 开不了就说明原因，仍可回车恢复
	w.write(w.home+"/bin/rex", "#!/bin/sh\necho 连不上服务 >&2\nexit 1\n")
	w.env = append(w.env, "PATH="+w.home+"/bin:"+fakes+":"+os.Getenv("PATH"))
	out = w.pick("画架构图", until+"画架构图", inWindow, until+"恢复失败：rex：连不上服务", "\r")
	w.match(out, "假的 agy --conversation "+id(6))
}

func Test选择器停顿后自动重排(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for n, at := range map[int]string{7: "2026-12-06T00:00:00Z", 9: "2026-12-05T00:00:00Z"} {
		w.write(fmt.Sprintf("%s/.pi/agent/sessions/x/%d.jsonl", w.home, n), jsonl(M{"type": "session", "id": id(n), "cwd": w.repo}, piMessage(at, "登录 页面 报错"), piMessage(at, fmt.Sprintf("只在预览里看得到的%d号", n))))
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.WriteString(rw, `{"answers":{"pick":{"probabilities":{"s0":0.1,"s1":0.8}}}}`)
	}))
	defer srv.Close()
	base := append(w.env, "RESUME_JEV_URL="+srv.URL)
	const enter, down, ranked, on7, on9 = "\r", "\x1b[B", until + "已由 Jev 重排", until + "只在预览里看得到的7号", until + "只在预览里看得到的9号"
	for _, c := range []struct {
		name, delay, query string
		steps              []string
		calls              int32
		opened             int
	}{
		{"打开时带多个词，停顿后重排一次", "", "登录 页面", []string{ranked, on9, enter}, 1, 9},
		{"连续打字只在停下后问一次", "1s", "登录", []string{on7, " ", "200ms", "页", "200ms", "面", ranked, on9, enter}, 1, 9},
		{"移动光标就取消重排", "2s", "登录 页面", []string{on7, down, on9, "2500ms", enter}, 0, 9},
		{"manual 不自动重排", "manual", "登录 页面", []string{on7, "1s", enter}, 0, 7},
		{"manual 下 Ctrl-R 仍可重排", "manual", "登录 页面", []string{on7, "\x12", ranked, on9, enter}, 1, 9},
	} {
		w.env = append(base, "RESUME_JEV_DELAY="+c.delay)
		calls.Store(0)
		out := w.pick(c.query, c.steps...)
		if want := "假的 pi --session " + w.home + fmt.Sprintf("/.pi/agent/sessions/x/%d.jsonl", c.opened); !strings.Contains(out, want) || calls.Load() != c.calls {
			t.Errorf("%s：调用 %d 次，应为 %d；应打开会话 %d\n%q", c.name, calls.Load(), c.calls, c.opened, out[max(0, len(out)-600):])
		}
	}
	w.env = append(base, "RESUME_JEV_DELAY=快一点")
	w.match(w.pick("登录"), "RESUME_JEV_DELAY=快一点 不对")

	w.env = base
	srv.Close()
	w.match(w.pick("登录 页面", until+"Jev 不可用", enter), "Jev 不可用，按本地排序")
}

func (w *world) json(args ...string) (out []item) {
	w.Helper()
	r := w.run(append([]string{"--json"}, args...)...)
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil || r.code != 0 {
		w.Fatalf("%v %+v", err, r)
	}
	return out
}

func TestJSON输出给agent用(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	got := w.json("订单")[0]
	w.equal(got.Excerpts[0], "你：…排查 100%_失败 的订单…")
	got.Excerpts, got.Time = nil, ""
	w.equal(fmt.Sprint(got), fmt.Sprint(item{Title: "排查 100%_失败 的订单", metadata: metadata{Kind: "session", ID: id(1), Agent: "claude", State: "running", Cwd: w.repo, Branch: "main",
		File: w.home + "/.claude/projects/p1/" + id(1) + ".jsonl"}}))
	w.equal(w.json("修登录")[0].State, "dir_deleted")
	w.equal(w.json("老会话")[0].State, "archived")
	w.equal(w.json("画架构图")[0].State, "ready")
	w.equal(w.json("lonely")[0].File, "")
	w.equal(w.json("lonely")[0].Kind, "worktree")
	w.equal(w.run("没有这种内容", "--json").stdout, "[]\n") // 选项放在后面也认
}

func Test列表不含正在调用它的会话(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.env = append(w.env, "PI_SESSION_ID="+id(4), "INSIDE=1")
	w.equal(len(w.json("修登录")), 0)
	w.equal(len(w.json("订单")), 0)
	w.match(w.run("订单").stdout, "没有匹配")
	w.equal(len(w.json("画架构图")), 1)
}

func TestOnboard交互选择返回和退出(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.env = append(w.env, "RESUME_JEV_URL=https://private.example", "RESUME_JEV_KEY=private-key")
	const start = until + "resume · 找回对话，接着聊"
	out := w.pick("onboard", start, "3\r", until+"回车保持原样", "\x1b", "100ms", "q")
	file := w.home + "/.config/resume/settings.json"
	if exists(file) || !strings.Contains(out, "\x1b[?1049l") {
		t.Fatal("取消应恢复终端并跳过写入")
	}
	out = w.pick("onboard", start, "3\r", until+"回车保持原样", "\x1b[A\r", until+"已保存：搜索排序", "4\r3\r", until+"已保存：输入联想", "q")
	_, summary, ok := strings.Cut(out, "\x1b[?1049l")
	if !ok || strings.Contains(out, "private") {
		t.Fatal("应恢复终端并隐藏私密设置")
	}
	w.match(summary, "搜索排序：Jev · 按 Ctrl-R 排序")
	w.match(w.run("onboard").stdout, "输入联想：Jev")
	var cfg settings
	if readJSON(file, &cfg) != nil || cfg != (settings{Rank: "manual", Suggest: "jev"}) {
		t.Fatal("只应保存选择，环境里的地址和密钥应留在环境里")
	}
	if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("设置文件权限应为 0600")
	}
	if exists(w.home + "/.cache/resume") {
		t.Fatal("onboard should skip indexing")
	}
}

func TestOnboard(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.match(w.run("--help").stdout, "resume onboard")
	w.match(w.run("--skill").stdout, "resume onboard")
	r := w.run("onboard")
	w.equal(r.code, 0)
	w.match(r.stdout, "搜索排序：仅本机")
	w.match(r.stdout, askRecap)
	w.env = append(w.env, "RESUME_SUGGEST=jev")
	w.match(w.run("onboard").stdout, "Jev 未启用，使用本地联想")
	w.env = append(w.env, "RESUME_JEV_URL=https://private.example", "RESUME_JEV_KEY=private-key", "RESUME_JEV_MODEL=private-model")
	r = w.run("onboard")
	w.equal(r.code, 0)
	w.match(r.stdout, "搜索排序：Jev · 自动排序")
	if strings.Contains(r.stdout+r.stderr, "private") {
		t.Fatal("onboard printed private settings")
	}
	if _, err := os.Stat(w.home + "/.cache/resume"); !os.IsNotExist(err) {
		t.Fatal("onboard should skip indexing")
	}
	w.claude(7, w.repo, "onboard", "main", "default", "cli")
	w.match(w.run("--", "onboard").stdout, id(7))
	w.match(w.run("--json", "onboard").stdout, id(7))
}

func TestShow和内置skill(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.match(w.run("--show", id(4)[:9], "登录").stdout, `重建工作树[\s\S]*命中[\s\S]*修登录`)
	w.equal(w.run("--show").code, 1)
	w.match(w.run("--skill").stdout, `^---\nname: resume-context\n`)
}

func Test写错的选项报错_不当成关键词(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := w.run("--limit", "订单")
	w.equal(r.code, 1)
	w.match(r.stderr, "不认识的选项 --limit")
	w.match(w.run("--json", "-o", id(1)).stderr, "不能一起用")
	w.match(w.run("--", "--limit").stdout, "没有匹配")
}

func Test终端不能开新窗口时不动工作树_并说明怎么恢复(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	git, _ := exec.LookPath("git")
	os.Mkdir(w.home+"/norex", 0o755)
	os.Symlink(git, w.home+"/norex/git")
	w.env = append(w.env, "PATH="+w.home+"/norex:/usr/bin:/bin", "TERMINAL=alacritty")
	r := w.run("-o", id(3))
	w.equal(r.code, 1)
	w.match(r.stderr, "不能由程序开新窗口.*resume "+id(3))
	w.equal(exists(w.trees+"/T1-recorded"), false)
}

func Test没配归档目录时_删掉的会话照样消失(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.env = append(w.env, "RESUME_ARCHIVE=")
	w.match(w.run("老会话").stdout, "没有匹配")
	w.equal(w.json("修登录")[0].State, "dir_deleted")
	os.Remove(w.home + "/.pi/agent/sessions/x/a.jsonl")
	w.equal(len(w.json("修登录")), 0)
}

func Test索引写不了时_有旧的就用旧的(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	cache := w.home + "/.cache/resume"
	os.MkdirAll(cache, 0o700)
	os.Chmod(cache, 0o500)
	r := w.run("--json", "订单")
	w.equal(r.code, 1)
	w.match(r.stderr, "写不了索引.*~/.local/share/resume")
	os.Chmod(cache, 0o700)
	w.run()
	w.pi(1, "紫色大象")
	os.Chmod(cache+"/lock", 0o400)
	os.Chmod(cache, 0o500)
	defer os.Chmod(cache, 0o700)
	w.equal(len(w.json("订单")), 1)
	w.equal(len(w.json("紫色大象")), 0)
}

func (w *world) pi(n int, text string) string {
	w.Helper()
	f := fmt.Sprintf("%s/.pi/agent/sessions/many/%d.jsonl", w.home, n)
	w.write(f, jsonl(M{"type": "session", "id": fmt.Sprintf("%08d-0000-4000-8000-00000000abcd", n), "cwd": w.repo}, piMessage("2026-12-06T00:00:00Z", text)))
	return f
}

func Test增删改很多次后_结果不丢不重_块也不会越攒越多(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var last string
	for n := range 220 {
		last = w.pi(n, fmt.Sprintf("批量会话 第%d号 共同话题", n))
	}
	blocks := func() []string { l, _ := filepath.Glob(w.home + "/.cache/resume/seg-*"); return l }
	w.equal(w.json("第7号")[0].Title, "批量会话 第7号 共同话题")

	w.pi(7, "改过的内容 紫色大象")
	os.Remove(last)
	w.equal(len(w.json("紫色大象")), 1)
	w.equal(w.json("紫色大象")[0].Title, "改过的内容 紫色大象")
	for _, s := range w.json("第7号") {
		w.equal(strings.Contains(s.Title, "第7号"), false)
	}
	w.equal(strings.Contains(w.run("第219号").stdout, "第219号"), false)

	for n := range 12 {
		w.pi(1000+n%3, fmt.Sprintf("新一批 第%d号", n))
		w.equal(len(w.json("新一批", fmt.Sprintf("第%d号", n))) > 0, true)
	}
	w.equal(len(w.json("紫色大象")), 1)
	w.equal(w.json("新一批", "第11号")[0].Title, "新一批 第11号")
	if n := len(blocks()); n > 4 {
		t.Errorf("攒了 %d 块", n)
	}

	os.Remove(blocks()[0]) // 清缓存的工具只删了其中一个文件，要能自己重建
	w.equal(len(w.json("紫色大象")), 1)
	os.Truncate(blocks()[0], 1000)
	w.equal(len(w.json("紫色大象")), 1)
}

func Test几个进程同时首次运行(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for n := range 250 {
		w.pi(n, fmt.Sprintf("批量会话 第%d号", n))
	}
	out := make(chan result)
	for range 6 {
		go func() { out <- w.run("--json", "第33号") }()
	}
	for range 6 {
		r := <-out
		var got []item
		json.Unmarshal([]byte(r.stdout), &got)
		if r.code != 0 || r.stderr != "" || len(got) == 0 || got[0].Title != "批量会话 第33号" {
			t.Errorf("%+v", r)
		}
	}
}

func Test会话目录是软链接也能找到(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.write(w.home+"/disk/2026/12/r.jsonl", jsonl(M{"type": "session_meta", "payload": M{"id": id(7), "cwd": w.repo, "source": "cli"}},
		M{"type": "response_item", "timestamp": "2026-12-01T00:00:00Z", "payload": M{"type": "message", "role": "user", "content": []M{{"type": "input_text", "text": "放在别的盘上"}}}}))
	os.MkdirAll(w.home+"/.codex", 0o755)
	os.Symlink(w.home+"/disk", w.home+"/.codex/sessions")
	w.equal(len(w.json("放在别的盘上")), 1)
}

func Test字面命中不受切词影响(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.pi(1, "看下 JY-1234 和 go.mod，C++ 的 café 页面")
	w.pi(2, "JY 项目第 1234 行，go 的 mod 文件，C 语言")
	for q, want := range map[string]int{"JY-1234": 1, "y-12": 1, "go.mod": 1, "C++": 1, "café": 1, "1234 行": 2, "看下 JY-1234": 1} {
		got := w.json(strings.Fields(q)...)
		if len(got) == 0 || got[0].ID[:8] != fmt.Sprintf("%08d", want) {
			t.Errorf("搜 %q 得到 %v", q, got)
		}
	}
	w.equal(len(w.json("C++")), 2) // 第二个只命中 c，排在后面
	w.match(w.json("cafe")[0].Title, "café")
}

func Test筛选条件(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for q, want := range map[string]string{
		"agent:claude":             "1 3",
		"agent:claude,agy":         "1 3 6",
		"agent:cl":                 "1 3", // 名字可以只写开头
		"-agent:claude,codex":      "4 6",
		"agent:claude,!codex":      "1 3",
		"dir:APP":                  "1 3 4 6",
		"dir:app,!worktrees":       "1 6",
		"-dir:worktrees 记了":        "",
		"date:>1w agent:codex":     "5",
		"agent:claude 结账页 dir:T1-": "3",
		"没有的agent:claude":          "",
	} {
		var got []string
		for _, s := range w.json(strings.Fields(q)...) {
			if s.Kind == "session" {
				got = append(got, s.ID[7:8])
			}
		}
		slices.Sort(got)
		w.equal(q+" → "+strings.Join(got, " "), q+" → "+want)
	}
}

func Test拼错也能找到(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.pi(1, "给 authentication 加 middleware")
	w.pi(2, "authentication 失败时重试")
	w.pi(3, "middleware 的 middleware")
	for q, want := range map[string]int{"authentication midleware": 1, "autentication 重试": 2, "middlewrae": 3, "authentcaion 失败": 2} {
		if got := w.json(strings.Fields(q)...); len(got) == 0 || !strings.HasSuffix(got[0].ID[:8], fmt.Sprint(want)) {
			t.Errorf("搜 %q 得到 %v", q, got)
		}
	}
	w.equal(len(w.json("zuthentication")), 0) // 首字母错的不找
	w.pi(4, "把 middlewave 改名")
	w.equal(w.json("middlewave", "没有的词")[0].Title, "把 middlewave 改名") // 少见的词真有人写过，就先给它
	w.equal(len(w.json("1235")), 0)
}

func TestPickerAgentIcons(t *testing.T) {
	w := newWorld(t)
	w.env = append(w.env, "LANG=zh_CN.UTF-8", "TERM_PROGRAM=rex", "TMUX=", "STY=", "WEZTERM_EXECUTABLE=", "RESUME_ASCII=0")
	w.run()
	out := w.pick("", until+"画架构图", "\x1b_Gi=5471;OK\x1b\\", until+"\x1b_Ga=p,", "订单", until+"排查 100%_失败", "\x1b")
	if !strings.Contains(out, kittyQuery) || strings.Count(out, "\x1b_Ga=t,") != len(agents) || !strings.Contains(out, "\x1b_Ga=d,d=y,") {
		t.Fatal("missing Kitty handshake, uploads or row cleanup")
	}
	w.env = append(w.env, "RESUME_ASCII=1")
	if out := w.pick("", until+"画架构图", "\x1b"); strings.Contains(out, "\x1b_G") {
		t.Fatal("ASCII mode sent graphics commands")
	}
}

func TestConcurrentNotesInitialization(t *testing.T) {
	emptyHome(t)
	start := make(chan struct{})
	var group sync.WaitGroup
	const writers = 12
	for i := range writers {
		group.Go(func() {
			<-start
			db, err := openNotes()
			if err != nil {
				t.Error(err)
				return
			}
			defer db.Close()
			if _, err = db.Exec(putNote, fmt.Sprint(i), "/repo", "/repo", "main", "sha", i); err != nil {
				t.Error(err)
			}
		})
	}
	close(start)
	group.Wait()
	db, err := openNotes()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRow("SELECT count(*) FROM n").Scan(&count); err != nil || count != writers {
		t.Fatalf("got %d notes, want %d: %v", count, writers, err)
	}
}
