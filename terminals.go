package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 切到会话所在的窗口、开新窗口。只在用户真的要切、要开时才调用，每个终端一套命令

// 父进程名的开头 → 终端
var apps = []struct{ name, app string }{{"rex", "Rex"}, {"tmux", "tmux"}, {"ghostty", "Ghostty"}, {"iTerm", "iTerm2"}, {"Terminal", "Terminal"},
	{"wezterm", "WezTerm"}, {"kitty", "kitty"}}

var bundle = regexp.MustCompile(`/([^/]+)\.app/`)

// 离得最近的终端：tmux 里的会话算 tmux，由 focus 再去找外面那层。不认识的终端返回它自己的名字
func appOf(procs map[int]proc, pid int) string {
	up := lineage(procs, pid)
	if len(up) < 2 {
		return ""
	}
	for _, p := range up[1:] {
		for _, a := range apps {
			if strings.HasPrefix(p.name, a.name) {
				return a.app
			}
		}
	}
	top := up[len(up)-1]
	if args := system.args(top.pid); len(args) > 0 {
		if m := bundle.FindStringSubmatch(args[0]); m != nil {
			return m[1]
		}
	}
	return top.name
}

// 测试时换掉，免得真的动用户的窗口
var command = func(bin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second) // macOS 第一次会弹窗问是否允许控制别的 app
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, args...).Output()
	var failed *exec.ExitError
	if errors.As(err, &failed) {
		err = errors.New(oneLine(string(failed.Stderr)))
	}
	if err != nil {
		err = fmt.Errorf("%s：%w", bin, err)
	}
	return strings.TrimSpace(string(out)), err
}

func commandJSON(v any, bin string, args ...string) error {
	out, err := command(bin, args...)
	if err == nil {
		err = json.Unmarshal([]byte(out), v)
	}
	return err
}

func hasRex() bool { _, err := exec.LookPath("rex"); return err == nil }

func focus(r running) (string, error) {
	procs := byPid(system.all())
	up := map[int]bool{}
	for _, p := range lineage(procs, r.pid) {
		up[p.pid] = true
	}
	if !up[r.pid] {
		return "", fmt.Errorf("进程 %d 已经退出，再试一次就会重新打开会话", r.pid)
	}
	switch r.app {
	case "Rex":
		return focusRex(up)
	case "tmux":
		return focusTmux(r, procs)
	case "Ghostty", "iTerm2", "Terminal":
		return r.app, script(focusScript[r.app], r.tty)
	case "WezTerm":
		var panes []struct {
			ID  int    `json:"pane_id"`
			TTY string `json:"tty_name"`
		}
		if err := commandJSON(&panes, "wezterm", "cli", "list", "--format", "json"); err != nil {
			return "", err
		}
		for _, p := range panes {
			if p.TTY == r.tty {
				if _, err := command("wezterm", "cli", "activate-pane", "--pane-id", strconv.Itoa(p.ID)); err != nil {
					return "", err
				}
				if runtime.GOOS == "darwin" { // activate-pane 不会把窗口提到最前
					command("open", "-b", "com.github.wez.wezterm")
				}
				return r.app, nil
			}
		}
	case "kitty":
		var list []struct {
			Tabs []struct {
				Windows []struct{ ID, Pid int }
			}
		}
		if err := commandJSON(&list, "kitten", "@", "ls"); err != nil {
			return "", fmt.Errorf("要先在 kitty.conf 里打开 allow_remote_control 和 listen_on，才能切到 kitty 的窗口（%w）", err)
		}
		for _, w := range list {
			for _, t := range w.Tabs {
				for _, w := range t.Windows {
					if up[w.Pid] {
						_, err := command("kitten", "@", "focus-window", "--match", "id:"+strconv.Itoa(w.ID))
						return r.app, err
					}
				}
			}
		}
	default:
		return "", fmt.Errorf("会话正在 %s 里跑（进程 %d，%s），resume 还不会切到这个终端，请自己切过去", first(r.app, "别的终端"), r.pid, r.tty)
	}
	return "", fmt.Errorf("在 %s 里没找到这个会话的窗口（进程 %d，%s），请自己切过去", r.app, r.pid, r.tty)
}

// 每个 pane 都要单独问一次它里面是哪个进程，所以一起问
func focusRex(up map[int]bool) (string, error) {
	var all struct {
		Sessions []struct {
			ID    string `json:"session_id"`
			Label string
		}
	}
	if err := commandJSON(&all, "rex", "session", "ls", "--json"); err != nil {
		return "", err
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var block, label string
	for _, s := range all.Sessions {
		wg.Go(func() {
			var list struct {
				Blocks []struct {
					ID string `json:"block_id"`
				}
			}
			commandJSON(&list, "rex", "block", "ls", "-s", s.ID, "--json")
			for _, b := range list.Blocks {
				wg.Go(func() {
					var in struct{ Child, Foreground struct{ Pid int } }
					commandJSON(&in, "rex", "block", "call", "-s", s.ID, "-b", b.ID, "process", "{}")
					if up[in.Child.Pid] || up[in.Foreground.Pid] {
						mu.Lock()
						block, label = b.ID, s.Label
						mu.Unlock()
					}
				})
			}
		})
	}
	wg.Wait()
	if block == "" {
		return "", errors.New("在 Rex 里没找到这个会话的 pane，请自己切过去")
	}
	_, err := command("rex", "focus", "-s", block, block)
	return "Rex「" + label + "」", err
}

// tmux 服务端启动时带的 -L、-S 决定了要连哪个 socket
func tmuxServer(procs map[int]proc, pid int) (server int, socket []string) {
	for _, p := range lineage(procs, pid) {
		if !strings.HasPrefix(p.name, "tmux") {
			continue
		}
		args := system.args(p.pid)
		for i := 1; i+1 < len(args) && strings.HasPrefix(args[i], "-"); i++ {
			if args[i] == "-L" || args[i] == "-S" {
				socket = []string{args[i], args[i+1]}
			}
			if slices.Contains([]string{"-L", "-S", "-f", "-c", "-T"}, args[i]) {
				i++
			}
		}
		return p.pid, socket
	}
	return 0, nil
}

func focusTmux(r running, procs map[int]proc) (string, error) {
	server, socket := tmuxServer(procs, r.pid)
	tmux := func(args ...string) (string, error) {
		return command("tmux", append(slices.Clone(socket), args...)...)
	}
	panes, err := tmux("list-panes", "-a", "-F", "#{pane_tty}\t#{pane_id}\t#{session_id}\t#{session_name}:#{window_index}")
	if err != nil {
		return "", err
	}
	for l := range strings.Lines(panes) {
		f := strings.SplitN(strings.TrimRight(l, "\n"), "\t", 4)
		if len(f) < 4 || f[0] != r.tty {
			continue
		}
		pane, session, where := f[1], f[2], "tmux "+f[3]
		if _, err := tmux("select-window", "-t", pane); err != nil {
			return "", err
		}
		if _, err := tmux("select-pane", "-t", pane); err != nil {
			return "", err
		}
		if here, _ := tmuxServer(procs, os.Getpid()); here == server { // 我们也在这个 tmux 里，换掉眼前的画面就行
			_, err := tmux("switch-client", "-t", session)
			return where, err
		}
		clients, err := tmux("list-clients", "-F", "#{client_pid}\t#{client_tty}\t#{session_id}")
		if err != nil {
			return "", err
		}
		var best []string // 正看着这个会话的窗口，没有就借用别的
		for l := range strings.Lines(clients) {
			if c := strings.Split(strings.TrimSpace(l), "\t"); len(c) == 3 && (best == nil || c[2] == session) {
				best = c
			}
		}
		if best == nil {
			return "", fmt.Errorf("会话在 tmux 里跑，但没有窗口连着它。运行 %s 接上", quote(append(append([]string{"tmux"}, socket...), "attach", "-t", strings.TrimPrefix(where, "tmux "))))
		}
		if best[2] != session {
			if _, err := tmux("switch-client", "-c", best[1], "-t", session); err != nil {
				return "", err
			}
		}
		pid, _ := strconv.Atoi(best[0])
		if outer, err := focus(running{pid, best[1], appOf(procs, pid)}); err != nil {
			where += "（外层窗口要自己切：" + err.Error() + "）" // tmux 里已经选中了
		} else {
			where += "，在 " + outer
		}
		return where, nil
	}
	return "", fmt.Errorf("在 tmux 里没找到这个会话的窗口（进程 %d，%s），请自己切过去", r.pid, r.tty)
}

// 值一律走 argv，不拼进脚本
func script(text string, args ...string) error {
	_, err := command("osascript", append([]string{"-e", text}, args...)...)
	if err != nil && strings.Contains(err.Error(), "-1743") {
		return errors.New("macOS 不允许控制这个终端：到「系统设置 → 隐私与安全性 → 自动化」里允许后再试")
	}
	return err
}

const notFound = `
	error "没找到这个会话的窗口，请自己切过去"
end run`

var focusScript = map[string]string{
	"Ghostty": `on run argv
	tell application "Ghostty"
		repeat with t in terminals
			if tty of t is item 1 of argv then
				focus t
				activate
				return
			end if
		end repeat
	end tell` + notFound,
	"iTerm2": `on run argv
	tell application "iTerm2"
		repeat with w in windows
			repeat with t in tabs of w
				repeat with s in sessions of t
					if tty of s is item 1 of argv then
						select w
						select t
						select s
						activate
						return
					end if
				end repeat
			end repeat
		end repeat
	end tell` + notFound,
	"Terminal": `on run argv
	tell application "Terminal"
		repeat with w in windows
			repeat with t in tabs of w
				if tty of t is item 1 of argv then
					set selected of t to true
					set frontmost of w to true
					activate
					return
				end if
			end repeat
		end repeat
	end tell` + notFound,
}

// 参数一是目录，二是要输入的命令。输入到用户自己的 shell 里：PATH 才完整，agent 退出后窗口也还在
var openScript = map[string]string{
	"Ghostty": `on run argv
	tell application "Ghostty"
		set c to new surface configuration
		set initial working directory of c to item 1 of argv
		set initial input of c to (item 2 of argv) & linefeed
		if (count of windows) is 0 then
			new window with configuration c
		else
			new tab in front window with configuration c
		end if
	end tell
end run`,
	"iTerm2": `on run argv
	tell application "iTerm2"
		if (count of windows) is 0 then
			create window with default profile
		else
			tell current window to create tab with default profile
		end if
		tell current session of current window to write text (item 2 of argv)
	end tell
end run`,
	"Terminal": `on run argv
	tell application "Terminal"
		activate
		do script (item 2 of argv)
	end tell
end run`,
}

var bare = regexp.MustCompile(`^[\w@%+=:,./-]+$`)

// 给 shell 用的写法，bash、zsh、fish 都认
func quote(argv []string) string {
	out := make([]string, len(argv))
	for i, a := range argv {
		if out[i] = a; !bare.MatchString(a) {
			out[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(out, " ")
}

// 我们自己所在的终端
var here = sync.OnceValue(func() string { return appOf(byPid(system.all()), os.Getpid()) })

func openable(app string) bool {
	switch app {
	case "Ghostty", "iTerm2", "Terminal":
		return runtime.GOOS == "darwin"
	case "kitty":
		return os.Getenv("KITTY_LISTEN_ON") != ""
	}
	return app == "Rex" || app == "tmux" || app == "WezTerm"
}

// 不在认识的终端里时，装了 Rex 就开到 Rex 里
func canOpen() bool { return openable(here()) || hasRex() }

// 在当前终端里开新窗口或标签页，运行 argv
func openWindow(cwd, title string, argv []string) (string, error) {
	app, line := here(), "cd "+quote([]string{cwd})+" && "+quote(argv)
	// 控制字符会被终端当成按键，能跳出引号执行别的命令。目录和 id 来自会话文件，不能全信
	if strings.ContainsFunc(line+title, func(c rune) bool { return c < ' ' || c == 0x7f }) {
		return "", fmt.Errorf("目录、标题或会话 id 里有控制字符，不能在新窗口打开：%q", line)
	}
	if title = strings.TrimLeft(title, "- "); title == "" { // 开头的 - 会被当成选项
		title = filepath.Base(cwd)
	}
	if !openable(app) && hasRex() {
		app = "Rex"
	}
	switch app {
	case "Rex":
		args := []string{"new"}
		if b := os.Getenv("REX_BLOCK"); b != "" {
			args = []string{"window", "new", "-s", b, "--focus=false"}
		}
		_, err := command("rex", append(append(args, "-c", cwd, "--keep-open", title, "--"), argv...)...)
		return app, err
	case "tmux":
		literal := func(s string) string { return strings.ReplaceAll(s, "#", "##") } // tmux 会执行 #(…) 里的命令
		out, err := command("tmux", "new-window", "-d", "-c", literal(cwd), "-n", literal(title), "-P", "-F", "#{pane_id}\t#{session_name}:#{window_index}")
		if err != nil {
			return "", err
		}
		pane, where, _ := strings.Cut(out, "\t")
		if _, err := command("tmux", "send-keys", "-t", pane, "-l", "--", line); err != nil {
			return "", err
		}
		_, err = command("tmux", "send-keys", "-t", pane, "Enter")
		return "tmux " + where, err
	case "Ghostty", "iTerm2", "Terminal":
		return app, script(openScript[app], cwd, line)
	case "WezTerm":
		pane, err := command("wezterm", "cli", "spawn", "--cwd", cwd)
		if err != nil {
			return "", err
		}
		_, err = command("wezterm", "cli", "send-text", "--no-paste", "--pane-id", pane, "--", line+"\r")
		return app, err
	case "kitty":
		_, err := command("kitten", append([]string{"@", "launch", "--type=tab", "--keep-focus", "--hold", "--cwd", cwd, "--tab-title", title, "--"}, argv...)...)
		return app, err
	}
	return "", fmt.Errorf("不会在 %s 里开新窗口。去掉 -o，直接在当前终端恢复；或换到 Rex、tmux、Ghostty、iTerm2、Terminal、WezTerm、kitty 里运行", first(app, "这个终端"))
}
