package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 哪些会话正在跑，只看系统的进程表，不问终端：问一遍终端要 0.1 秒，留到真要切过去时再问

type proc struct {
	pid, ppid int
	tty, name string // 如 /dev/ttys001，没有终端时为空；程序名，可能被截短
	started   time.Time
}

type processes struct {
	all   func() []proc
	args  func(pid int) []string // 看不了别的用户的进程，返回空
	cwd   func(pid int) string
	files func(pid int) []string // 打开着的文件
}

// 正在跑某个会话的进程，app 是它所在的终端，认不出时为空
type running struct {
	pid      int
	tty, app string
}

func byPid(list []proc) map[int]proc {
	out := make(map[int]proc, len(list))
	for _, p := range list {
		out[p.pid] = p
	}
	return out
}

// 从 pid 自己开始，一路往上的父进程
func lineage(procs map[int]proc, pid int) (out []proc) {
	for p, ok := procs[pid]; ok && p.pid > 1 && len(out) < 64; p, ok = procs[p.ppid] {
		out = append(out, p)
	}
	return
}

// 可执行文件名 → agents 里的名字。Cursor 也装成 agent，见 agentOf
var programs = map[string]string{"claude": "claude", "codex": "codex", "pi": "pi", "agy": "agy", "cursor-agent": "cursor", "grok": "grok", "copilot": "copilot",
	"opencode": "opencode", "crush": "crush", "kimi": "kimi", "hermes": "hermes", "vibe": "vibe", "fx": "fx"}

var (
	interpreter = regexp.MustCompile(`^(node|bun|deno|python[\d.]*)$`)
	packages    = []struct{ path, agent string }{{"claude-code/", "claude"}, {"pi-coding-agent/", "pi"}, {"@openai/codex/", "codex"}, {"@github/copilot/", "copilot"}}
)

// 从命令行认出是哪个 agent。wrapped：用 node 等启动的，外面这层可能只是个壳
func agentIn(args []string) (agent string, wrapped bool) {
	if len(args) == 0 {
		return "", false
	}
	name := filepath.Base(args[0])
	if name == "agent" && strings.Contains(strings.Join(args[:min(len(args), 4)], " "), "/cursor-agent/") {
		return "cursor", false
	}
	if a := programs[name]; a != "" {
		return a, false
	}
	if !interpreter.MatchString(strings.ToLower(name)) {
		return "", false
	}
	for _, a := range args[1:] {
		if strings.HasPrefix(a, "-") {
			continue
		}
		for _, p := range packages {
			if strings.Contains(a, p.path) {
				return p.agent, true
			}
		}
		script := filepath.Base(a)
		return programs[strings.TrimSuffix(script, filepath.Ext(script))], true
	}
	return "", false
}

var (
	uuid = regexp.MustCompile(`[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}`)
	// 会话开着时，agent 自己也开着的文件
	sessionFile = regexp.MustCompile(`(?:/presence/|/sessions/.*/rollout-[^/]*-|/\.grok/sessions/[^/]+/|/\.cursor/chats/[^/]+/)(` + uuid.String() + `)`)
	idFlag      = regexp.MustCompile(`^(?:--resume|--session|--session-id|--conversation|--id|-r|-s|resume)(?:=(.+))?$`)
	plainID     = regexp.MustCompile(`^[\w.-]{6,}$`)
)

// 命令行里写明要恢复的会话。只认这几个选项后面的值：提示词里也可能提到别的会话 id
func idInArgs(args []string) string {
	for i, a := range args {
		m := idFlag.FindStringSubmatch(a)
		if m == nil {
			continue
		}
		v := m[1]
		if v == "" && i+1 < len(args) {
			v = args[i+1]
		}
		if id := uuid.FindString(v); id != "" { // pi 的 --session 可以是文件路径
			return id
		}
		if plainID.MatchString(v) && v[0] != '-' { // 有几家的 id 不是 UUID
			return v
		}
	}
	return ""
}

func liveDir() string { return home + "/.cache/resume/live" }

// 进程比记录还晚启动，说明原来的进程早已退出，pid 被别人用了。Linux 的启动时间只准到秒
func recordedFor(p proc, at time.Time) bool { return !p.started.After(at.Add(time.Second)) }

// 进程自己登记过的会话：Claude Code 自带的记录，或我们的 hook 记下的。中途换了会话也跟得上，所以比命令行可信
func recorded(p proc, agent string) string {
	if agent == "claude" {
		var d struct {
			SessionID string
			StartedAt int64
		}
		b, _ := os.ReadFile(home + "/.claude/sessions/" + strconv.Itoa(p.pid) + ".json")
		if json.Unmarshal(b, &d) == nil && recordedFor(p, time.UnixMilli(d.StartedAt)) {
			return d.SessionID
		}
	}
	file := liveDir() + "/" + strconv.Itoa(p.pid)
	if st, err := os.Stat(file); err == nil && recordedFor(p, st.ModTime()) {
		b, _ := os.ReadFile(file)
		return string(b)
	}
	return ""
}

// hook 调用：记下「上面这个 agent 进程正在跑会话 id」，顺手清掉已退出的
func recordRunning(id string) {
	if !plainID.MatchString(id) {
		return
	}
	procs := byPid(system.all())
	old, _ := os.ReadDir(liveDir())
	for _, f := range old {
		pid, _ := strconv.Atoi(f.Name())
		p, alive := procs[pid]
		if st, err := f.Info(); err == nil && (!alive || !recordedFor(p, st.ModTime())) {
			os.Remove(liveDir() + "/" + f.Name())
		}
	}
	for _, p := range lineage(procs, os.Getppid()) {
		if agent, _ := agentIn(system.args(p.pid)); agent != "" {
			os.MkdirAll(liveDir(), 0o700)
			os.WriteFile(liveDir()+"/"+strconv.Itoa(p.pid), []byte(id), 0o600)
			return
		}
	}
}

// 会话 id → 正在跑它的进程。进程自己不透露 id 时才用 newest：这个 agent 在这个目录里、since 之后还有活动的会话，最近的在前
func liveSessions(newest func(agent, cwd string, since time.Time) []string) map[string]running {
	list := system.all()
	procs, live := byPid(list), map[string]running{}
	type candidate struct {
		proc
		agent          string
		args, ids      []string
		wrapped, outer bool
	}
	var found []*candidate
	at := map[int]*candidate{}
	asked := make([]*candidate, len(list))
	parallel(len(list), func(i int) {
		if p := list[i]; p.tty != "" { // 后台跑的没有窗口可切
			args := system.args(p.pid)
			if agent, wrapped := agentIn(args); agent != "" {
				asked[i] = &candidate{proc: p, agent: agent, args: args, wrapped: wrapped}
			}
		}
	})
	for _, c := range asked {
		if c != nil {
			found, at[c.pid] = append(found, c), c
		}
	}
	for _, c := range found { // node 写的外壳会再启动真正的程序，两个只算一个
		if up := at[c.ppid]; up != nil && up.wrapped && up.agent == c.agent {
			up.outer = true
		}
	}
	places := map[string]int{} // 要用时才查：同一目录里开着几个同样的 agent
	place := func(c *candidate) string { return c.agent + "\n" + system.cwd(c.pid) }
	parallel(len(found), func(i int) {
		c := found[i]
		if c.outer {
			return
		}
		if id := recorded(c.proc, c.agent); id != "" {
			c.ids = []string{id}
		}
		if len(c.ids) == 0 && c.agent != "claude" {
			for _, f := range system.files(c.pid) {
				if m := sessionFile.FindStringSubmatch(f); m != nil {
					c.ids = append(c.ids, m[1])
				}
			}
		}
		if id := idInArgs(c.args); len(c.ids) == 0 && id != "" {
			c.ids = []string{id}
		}
	})
	for _, c := range found {
		if c.outer {
			continue
		}
		ids := c.ids
		if len(ids) == 0 {
			if len(places) == 0 {
				for _, o := range found {
					if !o.outer {
						places[place(o)]++
					}
				}
			}
			// 有两个就分不清谁是谁，宁可不标，也不切到别的会话上
			if _, cwd, _ := strings.Cut(place(c), "\n"); cwd != "" && places[place(c)] == 1 {
				if ids = newest(c.agent, cwd, c.started); len(ids) > 1 {
					ids = ids[:1]
				}
			}
		}
		for _, id := range ids {
			live[id] = running{c.pid, c.tty, appOf(procs, c.pid)}
		}
	}
	return live
}

var ancestors = sync.OnceValue(func() map[int]bool {
	out := map[int]bool{}
	for _, p := range lineage(byPid(system.all()), os.Getpid()) {
		out[p.pid] = true
	}
	return out
})

// 正在调用 resume 的那个会话。它刚写进了同样的关键词，列出来只会挡住真正要找的
func self(id string, live map[string]running) bool {
	for _, k := range []string{"CLAUDE_CODE_SESSION_ID", "CODEX_THREAD_ID", "PI_SESSION_ID"} {
		if id != "" && os.Getenv(k) == id {
			return true
		}
	}
	r, ok := live[id]
	return ok && ancestors()[r.pid]
}
