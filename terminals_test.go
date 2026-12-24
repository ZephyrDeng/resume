package main

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// 按命令开头给出回答，返回执行过的命令。没准备回答的命令返回空输出
func fakeCommand(t *testing.T, answers map[string]string) *[]string {
	old, log, mu := command, []string{}, sync.Mutex{}
	t.Cleanup(func() { command = old })
	command = func(bin string, args ...string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		line := strings.Join(append([]string{bin}, args...), "|")
		log = append(log, line)
		for k, v := range answers {
			if strings.HasPrefix(line, k) {
				if msg, bad := strings.CutPrefix(v, "!"); bad {
					return "", errors.New(msg)
				}
				return v, nil
			}
		}
		return "", nil
	}
	return &log
}

func inTerminal(t *testing.T, app string) {
	old := here
	t.Cleanup(func() { here = old })
	here = func() string { return app }
}

func same(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("得到\n%s\n应为\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func Test切到_Rex(t *testing.T) {
	fakeSystem(t, fake{proc: p(2, 1, "", "rex")}, fake{proc: p(5, 2, "/dev/ttys001", "login")}, fake{proc: p(6, 5, "/dev/ttys001", "zsh")}, fake{proc: p(7, 6, "/dev/ttys001", "claude")})
	log := fakeCommand(t, map[string]string{
		"rex|session|ls":                     `{"sessions":[{"session_id":"s1","label":"甲"},{"session_id":"s2","label":"乙"}]}`,
		"rex|block|ls|-s|s1":                 `{"blocks":[{"block_id":"b1"}]}`,
		"rex|block|ls|-s|s2":                 `{"blocks":[{"block_id":"b2"},{"block_id":"b3"}]}`,
		"rex|block|call|-s|s2|-b|b3|process": `{"child":{"pid":5},"foreground":{"pid":999}}`, // 前台可能是 agent 正在跑的命令
		"rex|block|call|-s|s1|-b|b1|process": `{"child":{"pid":55},"foreground":{"pid":56}}`,
		"rex|block|call|-s|s2|-b|b2|process": `!没有这个方法`,
	})
	where, err := focus(running{7, "/dev/ttys001", "Rex"})
	if err != nil || where != "Rex「乙」" {
		t.Error(where, err)
	}
	same(t, (*log)[len(*log)-1:], "rex|focus|-s|b3|b3")
	if _, err := focus(running{8, "/dev/ttys009", "Rex"}); err == nil || !strings.Contains(err.Error(), "已经退出") {
		t.Error(err)
	}
}

func Test切到_tmux(t *testing.T) {
	list := []fake{
		{proc: p(3, 1, "", "tmux: server"), args: []string{"tmux", "-f", "/etc/x", "-L", "工作", "new", "-S", "不是选项"}},
		{proc: p(7, 3, "/dev/ttys005", "claude")},
		{proc: p(20, 1, "", "ghostty"), args: []string{"/Applications/Ghostty.app/Contents/MacOS/ghostty"}},
		{proc: p(21, 20, "/dev/ttys009", "tmux")},
	}
	panes := "/dev/ttys004\t%1\t$0\ta:0\n/dev/ttys005\t%3\t$1\twork:2"
	r := running{7, "/dev/ttys005", "tmux"}

	fakeSystem(t, list...)
	log := fakeCommand(t, map[string]string{"tmux|-L|工作|list-panes": panes, "tmux|-L|工作|list-clients": "30\t/dev/ttys008\t$0\n21\t/dev/ttys009\t$1"})
	where, err := focus(r)
	if err != nil || where != "tmux work:2，在 Ghostty" {
		t.Error(where, err)
	}
	same(t, (*log)[1:], "tmux|-L|工作|select-window|-t|%3", "tmux|-L|工作|select-pane|-t|%3", "tmux|-L|工作|list-clients|-F|#{client_pid}\t#{client_tty}\t#{session_id}",
		"osascript|-e|"+focusScript["Ghostty"]+"|/dev/ttys009")

	// 没有窗口在看这个会话：借用看着别的会话的那个；外层是不认识的终端，也算切到了
	list[2] = fake{proc: p(20, 1, "", "alacritty"), args: []string{"alacritty"}}
	fakeSystem(t, list...)
	log = fakeCommand(t, map[string]string{"tmux|-L|工作|list-panes": panes, "tmux|-L|工作|list-clients": "21\t/dev/ttys009\t$0"})
	where, err = focus(r)
	if err != nil || !strings.HasPrefix(where, "tmux work:2（外层窗口要自己切：会话正在 alacritty 里跑") {
		t.Error(where, err)
	}
	same(t, (*log)[4:], "tmux|-L|工作|switch-client|-c|/dev/ttys009|-t|$1")

	log = fakeCommand(t, map[string]string{"tmux|-L|工作|list-panes": panes})
	if _, err = focus(r); err == nil || !strings.Contains(err.Error(), "tmux -L '工作' attach -t work:2") {
		t.Error(err)
	}

	// 我们也在这个 tmux 里
	fakeSystem(t, append(list, fake{proc: p(os.Getpid(), 3, "/dev/ttys004", "resume")})...)
	log = fakeCommand(t, map[string]string{"tmux|-L|工作|list-panes": panes})
	if where, err = focus(r); err != nil || where != "tmux work:2" {
		t.Error(where, err)
	}
	same(t, (*log)[3:], "tmux|-L|工作|switch-client|-t|$1")
}

func Test切到其他终端(t *testing.T) {
	fakeSystem(t, fake{proc: p(5, 1, "/dev/ttys001", "zsh")}, fake{proc: p(7, 5, "/dev/ttys001", "claude")})
	log := fakeCommand(t, map[string]string{
		"wezterm|cli|list": `[{"pane_id":1,"tty_name":"/dev/ttys000"},{"pane_id":4,"tty_name":"/dev/ttys001"}]`,
		"kitten|@|ls":      `[{"id":1,"tabs":[{"id":2,"windows":[{"id":8,"pid":4},{"id":9,"pid":5}]}]}]`,
	})
	go_ := func(app string) (string, error) { *log = nil; return focus(running{7, "/dev/ttys001", app}) }
	for _, app := range []string{"Ghostty", "iTerm2", "Terminal"} {
		if where, err := go_(app); err != nil || where != app {
			t.Error(where, err)
		}
		same(t, *log, "osascript|-e|"+focusScript[app]+"|/dev/ttys001")
	}
	if _, err := go_("WezTerm"); err != nil || (*log)[1] != "wezterm|cli|activate-pane|--pane-id|4" {
		t.Error(*log, err)
	}
	if _, err := go_("kitty"); err != nil || (*log)[1] != "kitten|@|focus-window|--match|id:9" {
		t.Error(*log, err)
	}
	if _, err := go_("Warp"); err == nil || !strings.Contains(err.Error(), "Warp 里跑（进程 7，/dev/ttys001）") || len(*log) > 0 {
		t.Error(err, *log)
	}
	fakeCommand(t, map[string]string{"osascript": "!execution error: Not authorized to send Apple events. (-1743)"})
	if _, err := focus(running{7, "/dev/ttys001", "Ghostty"}); err == nil || !strings.Contains(err.Error(), "自动化") {
		t.Error(err)
	}
}

func Test开新窗口(t *testing.T) {
	t.Setenv("REX_BLOCK", "b1")
	t.Setenv("PATH", "") // 没装 Rex
	argv := []string{"claude", "--resume", idA}
	line := "cd '/w/it'\\''s' && claude --resume " + idA
	for app, want := range map[string][]string{
		"Rex": {"rex|window|new|-s|b1|--focus=false|-c|/w/it's|--keep-open|标题 #(x)|--|claude|--resume|" + idA},
		"tmux": {"tmux|new-window|-d|-c|/w/it's|-n|标题 ##(x)|-P|-F|#{pane_id}\t#{session_name}:#{window_index}",
			"tmux|send-keys|-t|%7|-l|--|" + line, "tmux|send-keys|-t|%7|Enter"},
		"Ghostty":  {"osascript|-e|" + openScript["Ghostty"] + "|/w/it's|" + line},
		"iTerm2":   {"osascript|-e|" + openScript["iTerm2"] + "|/w/it's|" + line},
		"Terminal": {"osascript|-e|" + openScript["Terminal"] + "|/w/it's|" + line},
		"WezTerm":  {"wezterm|cli|spawn|--cwd|/w/it's", "wezterm|cli|send-text|--no-paste|--pane-id|12|--|" + line + "\r"},
		"kitty":    {"kitten|@|launch|--type=tab|--keep-focus|--hold|--cwd|/w/it's|--tab-title|标题 #(x)|--|claude|--resume|" + idA},
	} {
		inTerminal(t, app)
		log := fakeCommand(t, map[string]string{"tmux|new-window": "%7\twork:3", "wezterm|cli|spawn": "12"})
		if _, err := openWindow("/w/it's", "--标题 #(x)", argv); err != nil {
			t.Error(app, err)
		}
		same(t, *log, want...)
	}
	inTerminal(t, "Warp")
	log := fakeCommand(t, nil)
	if _, err := openWindow("/w", "t", argv); err == nil || !strings.Contains(err.Error(), "Warp") || canOpen() {
		t.Error(err)
	}
	inTerminal(t, "tmux")
	if _, err := openWindow("/w\x03\nrm x", "t", argv); err == nil || len(*log) > 0 {
		t.Error("控制字符会被终端当成按键", err)
	}
}

// 真的 tmux，用单独的 socket，不碰用户的会话
func Test真的_tmux(t *testing.T) {
	bin, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("没装 tmux")
	}
	dir := t.TempDir()
	// 冒充 claude 的程序：换名字的 shell，一直等着
	fakeClaude := dir + "/it's/claude"
	os.MkdirAll(dir+"/it's", 0o700)
	os.WriteFile(fakeClaude, []byte("#!/bin/sh\necho \"$PWD $*\" > "+dir+"/ran\nexec sleep 60\n"), 0o700)
	tmux := func(args ...string) string {
		c := exec.Command(bin, append([]string{"-L", "resume-test", "-f", "/dev/null"}, args...)...)
		c.Env = append(os.Environ(), "TMUX=", "SHELL=/bin/sh")
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %v：%v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	t.Cleanup(func() { exec.Command(bin, "-L", "resume-test", "kill-server").Run() })
	tmux("new-session", "-d", "-s", "work", "-x", "80", "-y", "24")
	os.Symlink("/bin/sh", dir+"/claude")
	tmux("new-window", "-t", "work", "exec "+dir+"/claude -c 'sleep 60; :' x --resume "+idA) // 参数留在进程表里
	tmux("select-window", "-t", "work:0")

	var r running
	for range 100 {
		if r = liveSessions(none)[idA]; r.pid != 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if r.app != "tmux" || r.tty == "" {
		t.Fatalf("没认出 tmux 里的会话 %+v", r)
	}
	if _, err := focus(r); err == nil || !strings.Contains(err.Error(), "attach -t work:1") {
		t.Error("没有窗口连着时要说明怎么接上", err)
	}
	if got := tmux("display-message", "-p", "-t", "work", "#{window_index}"); got != "1" {
		t.Error("没选中会话所在的窗口", got)
	}

	socket := tmux("display-message", "-p", "#{socket_path},#{pid},0")
	t.Setenv("TMUX", socket)
	inTerminal(t, "tmux")
	where, err := openWindow(dir+"/it's", "#(touch "+dir+"/坏了)", []string{fakeClaude, "--resume", "a b"})
	if err != nil || where != "tmux work:2" {
		t.Fatal(where, err)
	}
	var ran []byte
	for range 150 {
		if ran, _ = os.ReadFile(dir + "/ran"); len(ran) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.HasSuffix(strings.TrimSpace(string(ran)), "/it's --resume a b") {
		t.Errorf("命令没有在指定目录里跑起来：%q", ran)
	}
	if _, err := os.Stat(dir + "/坏了"); err == nil {
		t.Error("标题里的命令被 tmux 执行了")
	}
	if name := tmux("list-windows", "-t", "work", "-F", "#{window_index} #{window_name}"); !strings.Contains(name, "2 #(touch") {
		t.Error("标题不对", name)
	}
	if runtime.GOOS == "darwin" { // 已经用绝对路径连上的服务端，也要能从进程表找回 socket
		if n, s := tmuxServer(byPid(system.all()), r.pid); n == 0 || !slices.Equal(s, []string{"-L", "resume-test"}) {
			t.Error(n, s)
		}
	}
}
