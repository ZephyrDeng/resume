package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

type rexBlock struct {
	ID   string `json:"block_id"`
	Host string `json:"host_id"`
}
type rexWindow struct {
	ID     string `json:"window_id"`
	Label  string
	Focus  string `json:"focused_block_id"`
	Layers []struct{ Blocks []rexBlock }
	hint
	repo     project
	answered bool
}
type rexSession struct {
	ID       string `json:"session_id"`
	Revision int64
	Label    string
	Windows  []rexWindow
	repo     project
	busy     bool
	guards   []blockGuard
}

func rexCmd(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "rex", append([]string{"--autostart=false", "--timeout", "1500ms"}, args...)...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(s string) bool { return strings.HasPrefix(s, "REX_SERVER=") })
	return cmd
}

func localRex(ctx context.Context) func(any, ...string) error {
	return func(v any, args ...string) error {
		sub, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		var stdin *bytes.Buffer
		if args[0] == "do" {
			stdin = bytes.NewBufferString(args[len(args)-1])
			args = args[:len(args)-1]
		}
		cmd := rexCmd(sub, args...)
		if stdin != nil {
			cmd.Stdin = stdin
		}
		b, err := cmd.Output()
		if err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				err = fmt.Errorf("%w %s", err, oneLine(string(exit.Stderr)))
			}
			return fmt.Errorf("rex %s: %w", args[0], err)
		}
		return json.Unmarshal(b, v)
	}
}

func fullID(id, kind string) bool {
	v, ok := strings.CutPrefix(id, kind+":")
	return ok && validUUID(v)
}

func (o *organizer) list() ([]string, error) {
	var ls struct{ Sessions []rexSession }
	if err := o.rex(&ls, "ls", "--json", "--short=false"); err != nil {
		return nil, err
	}
	var ids []string
	for _, s := range ls.Sessions {
		if !fullID(s.ID, "session") || slices.Contains(ids, s.ID) {
			return nil, errors.New("Rex 会话列表无效")
		}
		ids = append(ids, s.ID)
	}
	return ids, nil
}

// 传给 Rex 的脚本固定，只从标准输入接收参数。
func (o *organizer) do(script string, in, out any) error {
	data, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return o.rex(out, "do", "--json", "-e", script, "--args", "-", string(data))
}

func (o *organizer) inspect(id string) (s rexSession, err error) {
	if !fullID(id, "session") {
		return s, errors.New("会话 ID 无效")
	}
	if err = o.rex(&s, "session", "inspect", id, "--json"); err != nil {
		return s, err
	}
	return s, checkView(id, s)
}

func checkView(id string, s rexSession) error {
	if s.ID != id || s.Revision <= 0 || s.Label == "" {
		return fmt.Errorf("%s 的快照无效", id)
	}
	for _, w := range s.Windows {
		if !fullID(w.ID, "window") || w.Label == "" {
			return errors.New("窗口 ID 无效")
		}
		for _, layer := range w.Layers {
			for _, b := range layer.Blocks {
				if !fullID(b.ID, "block") {
					return errors.New("分屏 ID 无效")
				}
			}
		}
	}
	return nil
}

// 每个 worker 同时最多有一个 Rex 请求。
func rexParallel(n int, work func(int) error) error {
	jobs := make(chan int, n)
	for i := range n {
		jobs <- i
	}
	close(jobs)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for range min(4, n) {
		wg.Go(func() {
			for i := range jobs {
				errs[i] = work(i)
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

const readViews = `
local out={}
for i,id in ipairs(rex.args.ids) do
  out[i]=assert(rex.call("session.attach",{session_id=id})).view
end
return out`

func (o *organizer) views(ids []string) ([]rexSession, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	for _, id := range ids {
		if !fullID(id, "session") {
			return nil, errors.New("会话 ID 无效")
		}
	}
	var out []rexSession
	if err := o.do(readViews, map[string]any{"ids": ids}, &out); err != nil {
		return nil, err
	}
	if len(out) != len(ids) {
		return nil, errors.New("会话列表不完整")
	}
	for i, s := range out {
		if err := checkView(ids[i], s); err != nil {
			return nil, err
		}
	}
	return out, nil
}

type blockQuery struct {
	SID, BID, Host string
	Title          bool
}
type blockInfo struct {
	Foreground struct {
		PID              int
		Cwd, Argv0, Name string
	}
	Busy, OK bool
	Terminal string
}
type blockGuard struct {
	BID, Host, Cwd string
	PID            int
	Busy           bool
}
type probe struct {
	blockQuery
	blockInfo
	win  *rexWindow
	repo project
}

// Rex 的 Lua 桥把空数组转为 {}，在桥内核对 records，缺失时保留会话。
const readBlocks = `
local host=assert(rex.call("server.status")).host_id
local out,attached={},{}
for i,q in ipairs(rex.args.blocks) do
  local id=q.SID
  if not attached[id] then
    assert(rex.call("session.attach",{session_id=id}))
    attached[id]=true
  end
  local function get(method)
    return rex.call("block.method",{session_id=id,block_id=q.BID,method=method})
  end
  local d={OK=false}
  if host==q.Host and host~="" then
    local proc,status=get("process"),get("program_status")
    local title=not q.Title or get("title")
    if proc and status and status.records and title then
      d.OK=true
      d.Foreground=proc.foreground
      if q.Title then d.Terminal=title.title end
      for _,r in ipairs(status.records) do
        if r.state=="working" or r.state=="blocked" then d.Busy=true end
      end
    end
  end
  out[i]=d
end
return out`

func (o *organizer) readProbes(probes []*probe) error {
	workers := min(4, len(probes))
	return rexParallel(workers, func(i int) error {
		part := probes[i*len(probes)/workers : (i+1)*len(probes)/workers]
		var in []blockQuery
		for _, p := range part {
			in = append(in, p.blockQuery)
		}
		var out []blockInfo
		if err := o.do(readBlocks, map[string]any{"blocks": in}, &out); err != nil {
			return err
		}
		if len(out) != len(part) {
			return errors.New("分屏信息不完整")
		}
		for j, p := range part {
			p.blockInfo = out[j]
		}
		return nil
	})
}

func (p *probe) call(o *organizer, v any, method ...string) error {
	return o.rex(v, append([]string{"block", "call", "-s", p.SID, "-b", p.BID}, method...)...)
}

func (o *organizer) observe(s rexSession) {
	labels := map[string]string{s.ID: s.Label}
	for _, w := range s.Windows {
		labels[w.ID] = w.Label
	}
	if old, ok := o.known[s.ID]; ok {
		for _, w := range old.Windows {
			if now, ok := labels[w.ID]; ok && w.Label != now && o.state[w.ID] != digest(now) {
				o.state[w.ID] = "manual"
			}
		}
		if old.Label != s.Label && o.state[s.ID] != digest(s.Label) {
			o.state[s.ID] = "manual"
		}
	}
	for id, label := range labels {
		if prev := o.state[id]; prev != "" && prev != digest(label) {
			o.state[id] = "manual"
		}
	}
}

func (o *organizer) evidence(ids []string, projects map[string]project) ([]rexSession, error) {
	sessions, err := o.views(ids)
	if err != nil {
		return nil, err
	}
	var probes []*probe
	for i := range sessions {
		s := &sessions[i]
		o.observe(*s)
		for j := range s.Windows {
			w := &s.Windows[j]
			found := false
			for _, layer := range w.Layers {
				for _, b := range layer.Blocks {
					found = found || b.ID == w.Focus
					probes = append(probes, &probe{blockQuery: blockQuery{s.ID, b.ID, b.Host, b.ID == w.Focus && (o.force || o.auto(*w, *s))}, win: w})
				}
			}
			if !found {
				s.busy = true
				s.repo.key = "invalid"
			}
		}
	}
	// 标题只读候选窗口的焦点分屏。目录和忙闲以所有分屏为准。
	if err := o.readProbes(probes); err != nil {
		return nil, err
	}
	procs := byPid(system.all())
	byID := map[string]*rexSession{}
	for i := range sessions {
		byID[sessions[i].ID] = &sessions[i]
	}
	var candidates []*probe
	for _, p := range probes {
		s := byID[p.SID]
		cwd := p.Foreground.Cwd
		if _, ok := projects[cwd]; !ok {
			projects[cwd] = o.project(cwd)
		}
		p.repo = projects[cwd]
		_, live := procs[p.Foreground.PID]
		if live && p.OK && p.repo.name != "" && p.BID == p.win.Focus {
			p.win.repo = p.repo
		}
		if !live || !p.OK || p.repo.key == "" || s.repo.key != "" && s.repo != p.repo {
			s.repo = project{key: "invalid"}
		} else {
			s.repo = p.repo
		}
		s.busy = s.busy || p.Busy
		s.guards = append(s.guards, blockGuard{p.BID, p.Host, cwd, p.Foreground.PID, p.Busy})
		if p.blockQuery.Title {
			candidates = append(candidates, p)
		}
	}
	titles := sync.OnceValue(func() map[string]string {
		u, _ := unitOf("codex", codexDir()+"/session_index.jsonl")
		if u.stamp != o.codexStamp {
			o.codexStamp, o.codexIndex = u.stamp, codexNames()
		}
		return o.codexIndex
	})
	rexParallel(len(candidates), func(i int) error {
		p := candidates[i]
		if p.win.repo.name != "" {
			p.win.hint = o.title(p, procs[p.Foreground.PID], titles)
		}
		return nil
	})
	return sessions, nil
}

var defaultWindow = lazyPattern(`(?i)^(Window [0-9a-f]{8}|shell|zsh|bash|codex|claude|pi|agy)$`)
var defaultSession = lazyPattern(`^([a-z]+-[a-z]+|shell|codex|claude|pi|agy)$`)

func (o *organizer) auto(w rexWindow, s rexSession) bool {
	return o.state[w.ID] != "manual" && (o.state[w.ID] == digest(w.Label) || defaultWindow().MatchString(w.Label) || w.Label == o.terminal(s.Label))
}

func (o *organizer) eligible(s rexSession) bool {
	return s.repo.name != "" && o.state[s.ID] != "manual" && (s.Label == s.repo.name || defaultSession().MatchString(s.Label) || o.state[s.ID] == digest(s.Label))
}

type change struct {
	rexSession
	name, dest, reason string
	windows            []rexWindow
	eligible           bool
}

func (c change) changed() bool {
	if c.dest != "" || c.name != c.Label {
		return true
	}
	for i, w := range c.windows {
		if w.Label != c.Windows[i].Label {
			return true
		}
	}
	return false
}

func better(a, b rexSession) bool {
	if a.busy != b.busy {
		return a.busy
	}
	if len(a.Windows) != len(b.Windows) {
		return len(a.Windows) > len(b.Windows)
	}
	if (a.Label == a.repo.name) != (b.Label == b.repo.name) {
		return a.Label == a.repo.name
	}
	return a.ID < b.ID
}

// 英文项目名按词匹配，避免把普通单词的尾部当成项目。
func containsTopic(text, term string) bool {
	for {
		left, right, ok := strings.Cut(text, term)
		if !ok {
			return false
		}
		if (left == "" || !asciiWord(left[len(left)-1])) && (right == "" || !asciiWord(right[0])) {
			return true
		}
		text = right
	}
}

func asciiWord(c byte) bool { return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' }

func (o *organizer) plan(sessions []rexSession) []change {
	out := make([]change, len(sessions))
	groups := map[string][]*change{}
	for i, s := range sessions {
		c := &out[i]
		*c = change{rexSession: s, name: s.Label, windows: slices.Clone(s.Windows)}
		hasProject := s.repo.name != ""
		for _, w := range s.Windows {
			hasProject = hasProject || w.repo.name != ""
		}
		canGroup := o.eligible(s)
		switch {
		case len(s.Windows) == 0:
			c.reason = "空会话"
			continue
		case !hasProject:
			c.reason = "项目未知、已排除或涉及多个项目"
			continue
		case s.repo.name != "" && !canGroup && !o.force:
			c.reason = "手动设置的会话名"
			continue
		}
		conflict := func(w rexWindow, repo project) bool {
			for _, term := range o.Conflict {
				t := strings.ToLower(term)
				topic := w.name
				if o.state[w.ID] == "" || o.state[w.ID] == "manual" {
					topic = w.Label + " " + topic
				}
				if t != "" && !strings.Contains(strings.ToLower(repo.name), t) && containsTopic(strings.ToLower(topic), t) {
					return true
				}
			}
			return false
		}
		if s.repo.name != "" {
			blocked := false
			for _, w := range s.Windows {
				blocked = blocked || conflict(w, s.repo)
			}
			if blocked {
				c.reason = "项目名称冲突"
				continue
			}
			c.name, c.reason = s.repo.name, s.repo.name
			if canGroup {
				groups[s.repo.key] = append(groups[s.repo.key], c)
			}
		} else {
			c.reason = "项目未知、已排除或涉及多个项目"
		}
		c.eligible = true
		for j, w := range s.Windows {
			if s.repo.name == "" && (w.repo.name == "" || w.origin == "fallback" || conflict(w, w.repo)) {
				c.windows[j].request = ""
				continue
			}
			// 刷新成功前保留已有模型标题，包括本批未选中的窗口。
			if w.request != "" && o.state["model:"+w.ID] == digest(w.ID+w.request) {
				c.windows[j].origin = "keep"
			} else if w.name != "" && (w.origin != "fallback" || o.state[w.ID] == "" && o.auto(w, s)) {
				c.windows[j].Label = w.name
			}
		}
	}
	for _, group := range groups {
		target := group[0]
		for _, c := range group[1:] {
			if better(c.rexSession, target.rexSession) {
				target = c
			}
		}
		for _, c := range group {
			if c != target && !o.noMove {
				if c.busy {
					c.reason = "会话正在工作或等待输入"
				} else {
					c.dest = target.ID
				}
			}
		}
	}
	if o.noRename {
		for i := range out {
			c := &out[i]
			c.name = c.Label
			c.windows = slices.Clone(c.Windows)
			if c.dest == "" {
				c.eligible = false
				c.reason = "已关闭改名"
			}
		}
	}
	return out
}
