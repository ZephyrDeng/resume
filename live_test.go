package main

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	idA = "aaaaaaaa-1111-4111-8111-111111111111"
	idB = "bbbbbbbb-2222-4222-8222-222222222222"
	idC = "cccccccc-3333-4333-8333-333333333333"
)

type fake struct {
	proc
	args  []string
	cwd   string
	files []string
}

// 换上假的进程表和空的家目录
func fakeSystem(t *testing.T, list ...fake) {
	oldSystem, oldHome := system, home
	t.Cleanup(func() { system, home = oldSystem, oldHome })
	home = t.TempDir()
	get := func(pid int) fake {
		i := slices.IndexFunc(list, func(f fake) bool { return f.pid == pid })
		if i < 0 {
			return fake{}
		}
		return list[i]
	}
	system = processes{
		all: func() (out []proc) {
			for _, f := range list {
				out = append(out, f.proc)
			}
			return
		},
		args:  func(pid int) []string { return get(pid).args },
		cwd:   func(pid int) string { return get(pid).cwd },
		files: func(pid int) []string { return get(pid).files },
	}
}

var noon = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

func p(pid, ppid int, tty, name string) proc { return proc{pid, ppid, tty, name, noon} }

func write(t *testing.T, file, text string, at time.Time) {
	t.Helper()
	os.MkdirAll(file[:strings.LastIndex(file, "/")], 0o700)
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(file, at, at)
}

func pids(live map[string]running) map[string]int {
	out := map[string]int{}
	for id, r := range live {
		out[id] = r.pid
	}
	return out
}

func none(string, string, time.Time) []string { return nil }

func Test从命令行认出会话(t *testing.T) {
	for line, want := range map[string][2]string{
		"claude --dangerously-skip-permissions --resume " + idA:                            {"claude", idA},
		"/x/bin/claude --resume=" + idA:                                                    {"claude", idA},
		"claude 看看 " + idA + " 为什么失败":                                                      {"claude", ""},
		"claude --resume --model opus":                                                     {"claude", ""},
		"node /opt/lib/node_modules/@anthropic-ai/claude-code/cli.js -r " + idA:            {"claude", idA},
		"codex resume " + idB:                                                              {"codex", idB},
		"codex resume --last":                                                              {"codex", ""},
		"node --no-warnings /x/node_modules/@openai/codex/bin/codex.js resume " + idB:      {"codex", idB},
		"pi --session /h/.pi/agent/sessions/--w--/2026-01-02T03_" + idC + ".jsonl":         {"pi", idC},
		"agy --conversation " + idA:                                                        {"agy", idA},
		"/h/bin/agent --use-system-ca /h/cursor-agent/versions/1/index.js --resume " + idA: {"cursor", idA},
		"agent --serve":                                      {"", ""},
		"opencode /w --session ses_4a5b6c7d8e":               {"opencode", "ses_4a5b6c7d8e"},
		"fx resume --id 01HZX3ABCDEF":                        {"fx", "01HZX3ABCDEF"},
		"/usr/bin/python3.13 /h/bin/hermes --resume 2026_ab": {"hermes", "2026_ab"},
		"crush --session " + idC:                             {"crush", idC},
		"node (vitest 3)":                                    {"", ""},
		"node /w/node_modules/.bin/vitest --session abcdefg": {"", "abcdefg"},
		"-zsh": {"", ""},
	} {
		args := strings.Fields(line)
		agent, _ := agentIn(args)
		if got := [2]string{agent, idInArgs(args)}; got != want {
			t.Errorf("%s：得到 %v，应为 %v", line, got, want)
		}
	}
}

func Test在跑的会话(t *testing.T) {
	asked := []string{}
	fakeSystem(t,
		fake{proc: p(2, 1, "", "rex")},
		// 命令行里是旧会话，claude 自己的记录才是现在这个
		fake{proc: p(10, 2, "/dev/ttys001", "2.1.357"), args: []string{"claude", "--resume", idB}},
		// pid 被重用：记录是前一个进程留下的
		fake{proc: p(11, 2, "/dev/ttys002", "claude"), args: []string{"claude"}, cwd: "/w/only"},
		// node 外壳和真正的 codex 只算一个，会话从打开的文件里认
		fake{proc: p(20, 2, "/dev/ttys003", "node"), args: []string{"node", "/x/@openai/codex/bin/codex.js"}, cwd: "/w/c"},
		fake{proc: p(21, 20, "/dev/ttys003", "codex"), args: []string{"codex"}, cwd: "/w/c", files: []string{"/dev/null", "/h/.codex/sessions/2026/01/02/rollout-2026-01-02T12-00-00-" + idC + ".jsonl"}},
		// 同一目录两个 pi，都没透露 id
		fake{proc: p(30, 2, "/dev/ttys004", "pi"), args: []string{"pi"}, cwd: "/w/two"},
		fake{proc: p(31, 2, "/dev/ttys005", "pi"), args: []string{"pi"}, cwd: "/w/two"},
		// 没有终端
		fake{proc: p(40, 2, "", "agy"), args: []string{"agy", "--conversation", "dddddddd-4444-4444-8444-444444444444"}},
	)
	write(t, home+"/.claude/sessions/10.json", fmt.Sprintf(`{"pid":10,"sessionId":%q,"startedAt":%d}`, idA, noon.Add(2*time.Second).UnixMilli()), noon)
	write(t, home+"/.claude/sessions/11.json", fmt.Sprintf(`{"pid":11,"sessionId":%q,"startedAt":%d}`, idB, noon.Add(-time.Hour).UnixMilli()), noon)
	live := liveSessions(func(agent, cwd string, since time.Time) []string {
		asked = append(asked, agent+" "+cwd)
		if !since.Equal(noon) {
			t.Error("since 应为进程的启动时间", since)
		}
		return []string{"newest-1", "newest-2"}
	})
	if want := map[string]int{idA: 10, "newest-1": 11, idC: 21}; !maps.Equal(pids(live), want) {
		t.Errorf("得到 %v，应为 %v", pids(live), want)
	}
	if live[idA] != (running{10, "/dev/ttys001", "Rex"}) {
		t.Error(live[idA])
	}
	if !slices.Equal(asked, []string{"claude /w/only"}) {
		t.Error("分不清的不该去猜", asked)
	}
}

func Test_hook_记下的会话(t *testing.T) {
	me := os.Getppid()
	fakeSystem(t,
		fake{proc: p(me, 60, "/dev/ttys001", "sh"), args: []string{"sh", "-c", "resume --hook"}},
		fake{proc: p(60, 1, "/dev/ttys001", "pi"), args: []string{"pi", "--session", idA}},
		fake{proc: p(61, 1, "/dev/ttys002", "pi"), args: []string{"pi"}, cwd: "/w"},
	)
	write(t, liveDir()+"/61", idC, noon.Add(-time.Hour)) // 上一个用 61 的进程
	write(t, liveDir()+"/99", idC, noon.Add(time.Hour))  // 已经退出
	recordRunning("../坏的 id")
	recordRunning(idB)
	if got := pids(liveSessions(none)); !maps.Equal(got, map[string]int{idB: 60}) {
		t.Error("换过会话后要以 hook 的为准", got)
	}
	left, _ := os.ReadDir(liveDir())
	if len(left) != 1 || left[0].Name() != "60" {
		t.Error("过期的记录没清掉", left)
	}
}

func Test正在调用的会话(t *testing.T) {
	for _, k := range []string{"CLAUDE_CODE_SESSION_ID", "CODEX_THREAD_ID", "PI_SESSION_ID"} {
		t.Setenv(k, "")
	}
	live := map[string]running{idA: {pid: os.Getppid()}, idB: {pid: 1}}
	if !self(idA, live) || self(idB, live) || self("", live) {
		t.Error("应该只认自己的父进程")
	}
	t.Setenv("CODEX_THREAD_ID", idC)
	if !self(idC, nil) {
		t.Error("环境变量里的没认出来")
	}
}

func Test_procfs(t *testing.T) {
	root := t.TempDir()
	write(t, root+"/stat", "cpu 1 2\nbtime 1767355200\n", noon)
	const stat = "42 (a) b (c) S 7 42 42 %d 42 4194304 1 2 3 4 5 6 7 8 20 0 1 0 12345 999 1\n"
	write(t, root+"/42/stat", fmt.Sprintf(stat, 34821), noon)
	write(t, root+"/42/cmdline", "node\x00/x y\x00\x00", noon)
	os.Mkdir(root+"/42/fd", 0o700)
	os.Symlink("/w", root+"/42/cwd")
	os.Symlink("/w/f", root+"/42/fd/3")
	os.Symlink("socket:[1]", root+"/42/fd/4")
	sys := procfs(root)
	want := []proc{{42, 7, "/dev/pts/5", "a) b (c", time.UnixMilli(1767355200000 + 123450)}}
	if got := sys.all(); !reflect.DeepEqual(got, want) {
		t.Errorf("得到 %v，应为 %v", got, want)
	}
	if !slices.Equal(sys.args(42), []string{"node", "/x y", ""}) || sys.cwd(42) != "/w" || !slices.Equal(sys.files(42), []string{"/w/f"}) {
		t.Error(sys.args(42), sys.cwd(42), sys.files(42))
	}
	for minor, tty := range map[int]string{63: "/dev/tty63", 64: "/dev/ttyS0", 255: "/dev/ttyS191"} {
		write(t, root+"/42/stat", fmt.Sprintf(stat, 4<<8|minor), noon)
		if got := sys.all()[0].tty; got != tty {
			t.Errorf("4:%d 得到 %s，应为 %s", minor, got, tty)
		}
	}
}

// 和 ps、自己知道的情况核对，证明直接读内核结构没读错位
func Test进程表和_ps_一致(t *testing.T) {
	f, err := os.Create(t.TempDir() + "/打开着")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	me := os.Getpid()
	wd, _ := os.Getwd()
	wd, _ = filepath.EvalSymlinks(wd)
	if system.cwd(me) != wd || !slices.Equal(system.args(me), os.Args) {
		t.Error(system.cwd(me), system.args(me))
	}
	if !slices.ContainsFunc(system.files(me), func(p string) bool { return strings.HasSuffix(p, "/打开着") }) {
		t.Error("没找到打开着的文件", system.files(me))
	}
	c := exec.Command("ps", "-axo", "pid=,ppid=,tty=,lstart=")
	c.Env = append(os.Environ(), "LC_ALL=C")
	out, err := c.Output()
	if err != nil {
		t.Skip(err)
	}
	procs, same := byPid(system.all()), 0
	for l := range strings.Lines(string(out)) {
		f := strings.Fields(l)
		pid, _ := strconv.Atoi(f[0])
		p, ok := procs[pid]
		if !ok || strconv.Itoa(p.ppid) != f[1] { // 两次读取之间有进出
			continue
		}
		tty := strings.TrimPrefix(p.tty, "/dev/")
		if tty == "" {
			tty = "??"
			if runtime.GOOS == "linux" && strings.HasPrefix(f[2], "tty") { // 串口这类设备没有窗口可切，不认
				tty = f[2]
			}
		}
		at, _ := time.ParseInLocation(time.ANSIC, strings.Join(f[3:], " "), time.Local)
		if off := p.started.Sub(at).Abs(); tty != f[2] && f[2] != "?" || off > 2*time.Second {
			t.Errorf("进程 %d：得到 %s %v，ps 是 %s %v", pid, tty, p.started, f[2], at)
		}
		same++
	}
	if same < 20 {
		t.Error("只对上了", same)
	}
}
