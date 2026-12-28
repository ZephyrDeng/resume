package main

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
)

// 选择器。所有状态只在主循环里改，后台的事做完后把改动送进 post

const (
	accent = "38;5;75"
	hot    = "1;38;5;214" // 命中的词
	dim    = "38;5;244"
	green  = "38;5;71"
	red    = "38;5;167"
)

// 工作树视图里的一行：一个检出目录和在里面开过的会话
type group struct {
	path, repo, branch string
	gone               bool
	t                  int64
	sessions           []hit // 最近的在前
}

type ui struct {
	guide   *query // onboard: local sessions only, optionally scoped to the project week
	back    string
	suggest *completions
	*screen
	post  chan func()
	raw   *index // 磁盘上的索引
	x     *index // 加上没有会话的工作树
	trees *checkouts
	live  map[string]running

	input []rune
	cur   int
	view  int    // 0 会话，1 工作树
	in    *group // 只看这个工作树里的会话

	project func(cwd string) bool // 是不是在当前项目里

	found   []*session
	local   []string // found 在重排以前的顺序
	asked   bool     // 这次输入按过 Ctrl-R
	groups  []*group // 工作树视图的结果
	all     []*group // 全部工作树，按最近活动
	byRoot  map[string]*group
	byCwd   map[string]*group
	counts  map[string]int // 每种 agent 有几个会话
	limit   int
	sel     int
	top     int
	touched bool // 人已经在挑了，列表不能在手底下变
	marked  map[string]*session
	scroll  int // 预览往下滚了几行

	progress string
	note     string
	stop     context.CancelFunc // 取消等待中的重排
	notes    map[string]string  // 会话 → 恢复时会发生什么，算出来要跑 git
	present  map[string]bool    // 目录还在不在
	targets  []target           // 屏幕上能点的地方
	clicked  time.Time
	picked   []*session
	opened   map[string]time.Time // 刚在新窗口恢复的
	failed   map[string]string    // 会话 → 没能在新窗口恢复的原因
	done     bool
}

type target struct {
	x0, x1, y int
	do        func()
}

func pick(x *index, q string) error {
	wait, err := time.ParseDuration(jevDelay)
	if jevURL != "" && jevDelay != "manual" && (err != nil || wait < 0) {
		return fmt.Errorf("RESUME_JEV_DELAY=%s 不对，要写成 300ms、1s 这样的时间，或 manual", jevDelay)
	}
	scr, err := openScreen()
	if err != nil {
		return err
	}
	u := scr.picker(q)
	err = u.run(x)
	scr.close()
	if err != nil {
		return err
	}
	return u.resumePicked()
}

func (scr *screen) picker(q string) *ui {
	u := &ui{screen: scr, post: make(chan func(), 64), input: []rune(q), cur: len([]rune(q)), limit: 200,
		marked: map[string]*session{}, notes: map[string]string{}, present: map[string]bool{},
		opened: map[string]time.Time{}, failed: map[string]string{}, stop: func() {}}
	if wd, err := os.Getwd(); err == nil {
		u.project = projectAt(wd)
	}
	return u
}

func (u *ui) resumePicked() error {
	if len(u.picked) == 0 {
		return nil
	}
	live := liveSessions(u.x.newest) // 选择器可能开了很久，重新看哪些在跑
	for _, s := range u.picked {
		if err := resume(u.x, s, live, len(u.picked) > 1, os.Stdout, os.Stderr); err != nil {
			return err
		}
	}
	return nil
}

func (u *ui) run(x *index) error {
	defer u.closeSuggestions()
	defer func() { u.stop() }()
	if u.x == nil {
		if u.guide != nil {
			// The guide uses a refreshed snapshot and can return to the same selection.
			u.live = liveSessions(x.newest)
		}
		u.adopt(x, nil)
		u.search()
	}
	u.draw()
	if u.guide != nil {
		return u.interact()
	}
	go func() { // 列表不等这些，做完再补上
		live := liveSessions(x.newest)
		u.post <- func() { u.live = live }
	}()
	go func() {
		failed := func(err error) { u.post <- func() { u.progress = "更新索引失败：" + oneLine(err.Error()) } }
		trees := findTrees(x)
		u.post <- func() {
			before := u.x
			u.adopt(u.raw, trees)
			// The initial list already used this index. Only idle worktrees
			// or grouping can change its membership.
			if before != u.x || u.view != 0 || u.in != nil {
				u.search()
			}
		}
		if err := trees.note(); err != nil {
			failed(err)
		}
		first := len(x.segs) == 0
		now, err := x.refresh(func(part *index, done, total int) {
			u.post <- func() {
				if u.progress = fmt.Sprintf("更新索引 %d/%d", done, total); first {
					u.progress = fmt.Sprintf("首次运行，正在建立索引 %d/%d", done, total)
				}
				if part != nil {
					u.adopt(part, u.trees)
					u.search()
				}
			}
		})
		if err != nil {
			failed(err)
			return
		}
		if now != x {
			trees, live := findTrees(now), liveSessions(now.newest)
			u.post <- func() {
				u.live = live
				u.adopt(now, trees)
				u.search()
			}
		}
		u.post <- func() {
			if strings.HasPrefix(u.progress, "更新索引 ") || strings.HasPrefix(u.progress, "首次运行") {
				u.progress = ""
			}
		}
	}()
	return u.interact()
}

func (u *ui) interact() error {
	for !u.done {
		select {
		case e := <-u.events:
			u.key(e)
		case f := <-u.post:
			f()
		case sig := <-u.resize:
			if sig != syscall.SIGWINCH {
				return errors.New("终端已关闭")
			}
			u.size()
		}
		for more := true; more && !u.done; { // 攒着的一起处理，只搜一次、画一次
			select {
			case e := <-u.events:
				u.key(e)
			case f := <-u.post:
				f()
			default:
				more = false
			}
		}
		if !u.done {
			u.draw()
		}
	}
	return nil
}

// 换上新的索引和工作树
func (u *ui) adopt(x *index, trees *checkouts) {
	u.raw, u.x, u.trees = x, x, trees
	if trees != nil {
		u.x = x.withIdle(trees)
	}
	u.counts, u.byRoot, u.all = map[string]int{}, map[string]*group{}, nil
	if trees == nil { // 第一屏不等工作树
		for _, s := range x.segs {
			for i := range s.sessions {
				if !s.dead[i] && !s.is(i, isHidden) {
					u.counts[text(s.field(i, fAgent))]++
				}
			}
		}
		return
	}
	at := func(path string) *group {
		g := u.byRoot[path]
		if g == nil {
			g = &group{path: path}
			u.byRoot[path], u.all = g, append(u.all, g)
		}
		return g
	}
	for _, t := range trees.trees {
		g := at(t.path)
		g.repo, g.branch = t.repo, t.branch
		if t.path != t.repo {
			g.t = t.t
		}
	}
	u.byCwd = map[string]*group{}
	for _, s := range x.segs {
		for i := range s.sessions {
			if s.dead[i] || s.is(i, isHidden) {
				continue
			}
			u.counts[text(s.field(i, fAgent))]++
			cwd := text(s.field(i, fCwd))
			g, known := u.byCwd[cwd]
			if !known {
				if t := trees.of[cwd]; t != nil {
					g = at(t.path)
				} else if m := treePath.FindStringSubmatch(cwd); m != nil {
					g = at(m[1])
					g.gone = g.repo == ""
				}
				u.byCwd[cwd] = g
			}
			if g != nil {
				g.sessions = append(g.sessions, hit{slot: slot{s, i}, t: s.time(i)})
			}
		}
	}
	for _, g := range u.all {
		slices.SortStableFunc(g.sessions, newer)
		if len(g.sessions) > 0 {
			h := g.sessions[0]
			g.t, g.branch = max(g.t, h.t), first(g.branch, text(h.seg.field(h.i, fBranch)))
		}
	}
	u.all = slices.DeleteFunc(u.all, func(g *group) bool { return g.path == g.repo && len(g.sessions) == 0 })
	slices.SortStableFunc(u.all, func(a, b *group) int { return cmp.Compare(b.t, a.t) })
	if u.in != nil {
		u.in = u.byRoot[u.in.path]
	}
}

func (u *ui) groupOf(cwd string) *group {
	if g := u.byCwd[cwd]; g != nil {
		return g
	}
	return u.byRoot[cwd] // 没有会话的工作树
}

func (u *ui) query() query { return parseQuery(string(u.input), time.Now()) }

// 重新搜一遍。人已经在挑的话，光标跟着原来那一条走
func (u *ui) search() {
	kept := ""
	if u.touched && u.sel < u.rows() {
		kept = u.keyAt(u.sel)
	}
	q := u.query()
	if u.guide != nil {
		q.rules = append(q.rules, u.guide.rules...)
	}
	if u.in != nil {
		in := u.in
		q.rules = append(q.rules, func(s *segment, i int) bool { return u.groupOf(text(s.field(i, fCwd))) == in })
	}
	u.groups = nil
	if u.view == 0 {
		q.project = u.project
		limit := u.limit
		if u.week() {
			limit = 20
		}
		found, ids := u.x.search(q, limit), []string{}
		for _, s := range found {
			ids = append(ids, s.id)
		}
		if len(ids) > 0 && slices.Equal(ids, u.local) { // 后台更新没有改变结果，重排好的、正在重排的都留着
			return
		}
		u.stop()
		u.found, u.local, u.note = found, ids, ""
		if u.in == nil && u.guide == nil {
			u.rerankLater(q.text)
		}
	} else if q.text == "" && len(q.rules) == 0 {
		u.groups = u.all
	} else { // 名字对得上的在前，然后是里面有相关会话的
		seen := map[*group]bool{}
		add := func(g *group) {
			if g != nil && !seen[g] {
				seen[g] = true
				u.groups = append(u.groups, g)
			}
		}
		if terms := strings.Fields(lower(q.text)); len(q.rules) == 0 {
			for _, g := range u.all {
				if name := lower(g.path + "\n" + g.branch); !slices.ContainsFunc(terms, func(t string) bool { return !strings.Contains(name, t) }) {
					add(g)
				}
			}
		}
		for _, s := range u.x.search(q, 1000) {
			add(u.groupOf(s.cwd))
		}
	}
	u.sel = min(u.sel, max(0, u.rows()-1))
	if kept != "" {
		for i := range u.rows() {
			if u.keyAt(i) == kept {
				u.sel = i
				break
			}
		}
	}
}

func (u *ui) rows() int { return len(u.found) + len(u.groups) }

func (u *ui) keyAt(i int) string {
	if u.view == 0 {
		return u.found[i].id
	}
	return u.groups[i].path
}

// 停止打字后让 Jev 重排；开始挑选、继续打字都会取消
func (u *ui) rerankLater(q string) {
	wait, err := time.ParseDuration(jevDelay)
	if u.asked {
		wait, err = 0, nil
	}
	if err != nil || !jevWorthwhile(q) && !u.asked || u.touched || len(u.found) < 2 {
		return
	}
	u.rerank(q, wait)
}

func (u *ui) rerank(q string, wait time.Duration) {
	u.stop()
	ctx, stop := context.WithCancel(context.Background())
	list := slices.Clone(u.found)
	if u.stop = stop; wait == 0 {
		u.note = "Jev 重排中…"
	}
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		err := rerank(ctx, q, list)
		u.post <- func() {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				u.note = "Jev 不可用，按本地排序：" + oneLine(err.Error())
				return
			}
			u.found, u.note = list, "已由 Jev 重排"
		}
	}()
}

// 改了输入框里的字
func (u *ui) edited() {
	if u.suggest != nil {
		u.startSuggestions()
	}
	u.stop()
	u.found, u.local, u.asked, u.note = nil, nil, false, ""
	u.sel, u.top, u.scroll, u.touched, u.limit = 0, 0, 0, false, 200
	u.search()
}

func (u *ui) move(n int) {
	u.touched, u.scroll = true, 0
	if u.stop(); strings.HasSuffix(u.note, "…") {
		u.note = ""
	}
	u.sel = max(0, min(u.sel+n, u.rows()-1))
	if u.view == 0 && len(u.found) == u.limit && u.sel > u.limit-50 {
		u.limit *= 3
		u.search()
	}
}

func (u *ui) show(view int, in *group) {
	u.view, u.in = view, in
	u.input, u.cur = nil, 0
	u.edited()
}

func (u *ui) week() bool { return u.guide != nil && len(u.guide.rules) > 0 }

func (u *ui) key(e event) {
	if u.guide != nil && (e.key == "ctrl-t" || e.key == "ctrl-r") {
		return
	}
	if u.terminalReply(e) || u.suggestionKey(e.key) {
		return
	}
	word := func() int { // 光标前一个词的开头
		i := u.cur
		for i > 0 && unicode.IsSpace(u.input[i-1]) {
			i--
		}
		for i > 0 && !unicode.IsSpace(u.input[i-1]) {
			i--
		}
		return i
	}
	remove := func(from, to int) {
		if from < to {
			u.input, u.cur = slices.Delete(u.input, from, to), from
			u.edited()
		}
	}
	page := max(1, u.listHeight()-1)
	switch e.key {
	case "text":
		add := []rune(strings.Map(func(c rune) rune {
			if c < 0x20 {
				return ' '
			}
			return c
		}, e.text))
		u.input = slices.Insert(u.input, u.cur, add...)
		u.cur += len(add)
		u.edited()
	case "backspace":
		remove(max(0, u.cur-1), u.cur)
	case "delete", "ctrl-d":
		remove(u.cur, min(u.cur+1, len(u.input)))
	case "ctrl-w", "alt-backspace":
		remove(word(), u.cur)
	case "ctrl-u":
		remove(0, u.cur)
	case "left", "ctrl-b":
		u.cur = max(0, u.cur-1)
	case "right", "ctrl-f":
		u.cur = min(len(u.input), u.cur+1)
	case "ctrl-s":
		if u.week() {
			u.back, u.done = e.key, true
		}
	case "alt-left", "alt-b", "ctrl-left":
		u.cur = word()
	case "home", "ctrl-a":
		u.cur = 0
	case "end", "ctrl-e":
		u.cur = len(u.input)
	case "up", "ctrl-k", "ctrl-p":
		u.move(-1)
	case "down", "ctrl-j", "ctrl-n":
		u.move(1)
	case "page-up":
		u.move(-page)
	case "page-down":
		u.move(page)
	case "alt-up", "shift-up":
		u.scroll = max(0, u.scroll-3)
	case "alt-down", "shift-down":
		u.scroll += 3
	case "wheel-up", "wheel-down":
		n := 3
		if e.key == "wheel-up" {
			n = -3
		}
		if x, y := u.previewAt(); e.x >= x && e.y >= y {
			u.scroll = max(0, u.scroll+n)
		} else {
			u.move(n)
		}
	case "click":
		for _, t := range u.targets {
			if e.y == t.y && e.x >= t.x0 && e.x < t.x1 {
				t.do()
				return
			}
		}
	case "tab":
		if u.view == 0 && u.sel < len(u.found) {
			if s := u.found[u.sel]; u.marked[s.id] != nil {
				delete(u.marked, s.id)
			} else {
				u.marked[s.id] = s
			}
			u.move(1)
		}
	case "shift-tab":
		names := []string{""}
		for _, a := range agents {
			if u.counts[a.name] > 0 {
				names = append(names, a.name)
			}
		}
		u.only(names[(slices.Index(names, u.agent())+1)%len(names)])
	case "ctrl-t":
		u.show(1-u.view, nil)
	case "ctrl-r":
		if jevURL != "" && u.view == 0 && len(u.found) > 1 {
			u.asked = true
			u.rerank(u.query().text, 0)
		}
	case "enter", "ctrl-o":
		u.choose(e.key == "ctrl-o")
	case "esc":
		if u.in != nil {
			path := u.in.path
			u.show(1, nil)
			for i, g := range u.groups {
				if g.path == path {
					u.sel = i
				}
			}
			return
		}
		u.back, u.done = e.key, true
	case "ctrl-c", "ctrl-g", "ctrl-q", "quit":
		u.done = true
	}
}

func (u *ui) choose(inWindow bool) {
	if inWindow && !canOpen() {
		u.note = "这个终端不能由程序开新窗口"
		return
	}
	var picked []*session
	if u.view == 1 {
		if u.sel >= len(u.groups) {
			return
		}
		g := u.groups[u.sel]
		if len(g.sessions) > 0 && !inWindow {
			u.show(0, g)
			return
		}
		picked = []*session{{id: g.path, agent: "shell", cwd: g.path, branch: g.branch, title: filepath.Base(g.path)}}
	} else if len(u.marked) > 0 {
		if len(u.marked) > 1 && !canOpen() {
			u.note = "这个终端不能由程序开新窗口，一次只能恢复一个"
			return
		}
		for _, s := range u.marked {
			picked = append(picked, s)
		}
		slices.SortFunc(picked, func(a, b *session) int { return cmp.Compare(b.t, a.t) })
	} else if u.sel < len(u.found) {
		picked = []*session{u.found[u.sel]}
	} else {
		return
	}
	if inWindow {
		u.open(picked)
		return
	}
	u.picked, u.done = picked, true
}

// 在新窗口恢复，选择器留着接着挑
func (u *ui) open(list []*session) {
	// 按住 Ctrl-O 会连发，这时 agent 可能还没出现在进程表里，会重复打开
	list = slices.DeleteFunc(list, func(s *session) bool { return time.Since(u.opened[s.id]) < 5*time.Second })
	if len(list) == 0 {
		return
	}
	u.note = "正在新窗口恢复…"
	u.draw()
	live := liveSessions(u.x.newest)
	for i, s := range list {
		var out, warn strings.Builder
		copied := *s // 恢复时会改目录和文件，列表里的保持原样
		if err := resume(u.x, &copied, live, true, &out, &warn); err != nil {
			u.failed[s.id] = oneLine(err.Error())
			u.note = "恢复失败：" + u.failed[s.id]
			break
		}
		delete(u.failed, s.id)
		delete(u.marked, s.id)
		u.opened[s.id] = time.Now()
		if u.note = oneLine(out.String() + warn.String()); len(list) > 1 {
			u.note = fmt.Sprintf("已恢复 %d 个会话", i+1)
		}
		if g := u.groupOf(s.cwd); g != nil && g.gone {
			g.gone = !exists(g.path)
		}
	}
	clear(u.present) // 工作树可能刚重建
	x := u.x
	go func() { // agent 启动要一会儿，晚点再标成在跑
		time.Sleep(time.Second)
		live := liveSessions(x.newest)
		u.post <- func() { u.live = live }
	}()
}

// 输入框里写着只看哪种 agent；没写、写了几个都返回空
func (u *ui) agent() string {
	for _, w := range strings.Fields(string(u.input)) {
		if v, ok := strings.CutPrefix(w, "agent:"); ok && agentOf(v) != nil {
			return v
		}
	}
	return ""
}

// 点 agent 就是往输入框里写筛选条件，看得见，也学得会
func (u *ui) only(name string) {
	words := slices.DeleteFunc(strings.Fields(string(u.input)), func(w string) bool { return strings.HasPrefix(w, "agent:") })
	if name != "" {
		words = append([]string{"agent:" + name}, words...)
	}
	u.input = []rune(strings.Join(words, " "))
	if name != "" && len(words) == 1 {
		u.input = append(u.input, ' ')
	}
	u.cur = len(u.input)
	u.edited()
}

// In the guide, reserve a row for column names when there is room.
func (u *ui) listStart() int {
	if u.guide != nil && u.h >= 14 && u.w >= 40 {
		return 4
	}
	return 3
}

func (u *ui) wide() bool { return u.w >= 120 }

func (u *ui) listHeight() int {
	h := max(1, u.h-u.listStart()-1)
	if u.guide != nil && !u.wide() && h >= 6 {
		return min(max(1, u.rows()), h*9/20)
	}
	if u.wide() || h < 12 {
		return h
	}
	return h * 9 / 20
}

func (u *ui) listWidth() int {
	if u.wide() {
		return u.w * 11 / 20
	}
	return u.w
}

func (u *ui) previewAt() (x, y int) {
	if u.wide() {
		return u.listWidth(), u.listStart()
	}
	return 0, u.listStart() + u.listHeight()
}

func (u *ui) draw() {
	u.targets = nil
	w, h, lw, lh := u.w, u.h, u.listWidth(), u.listHeight()
	if u.sel < u.top {
		u.top = u.sel
	} else if u.sel >= u.top+lh {
		u.top = u.sel - lh + 1
	}
	q := u.query()
	terms := strings.Fields(lower(q.text + " " + strings.Join(q.toolTerms, " ")))
	for _, word := range strings.Fields(string(u.input)) {
		key, list, ok := strings.Cut(word, ":")
		if ok && (key == "branch" || key == "dir") {
			for _, val := range strings.Split(list, ",") {
				if val != "" && !strings.HasPrefix(val, "!") {
					terms = append(terms, lower(val))
				}
			}
		}
	}
	lines := make([]string, 0, h)
	lines = append(lines, u.tabs(w), u.prompt(w), u.chips(w))
	above := u.listStart()
	if above > len(lines) {
		r := u.cell()
		agent, dir, where := sessionColumns(lw)
		r.put(dim, "   会话", agent)
		r.to(agent)
		r.put(dim, "助手", agentWidth-1)
		if where > 0 {
			r.to(dir)
			r.put(dim, "目录", 4)
		}
		r.to(lw - 5)
		r.put(dim, "时间", 4)
		lines = append(lines, r.String())
	}
	var side []string
	if u.wide() {
		side = u.preview(w-lw-3, h-above-1, terms)
	}
	for i := range lh {
		r := u.cell()
		if n := u.top + i; n < u.rows() {
			u.targets = append(u.targets, target{0, lw, above + i, func() {
				twice := n == u.sel && time.Since(u.clicked) < 400*time.Millisecond
				u.clicked = time.Now()
				if u.move(n - u.sel); twice {
					u.choose(false)
				}
			}})
			if u.view == 0 {
				u.sessionRow(r, u.found[n], n == u.sel, lw, terms)
			} else {
				u.groupRow(r, u.groups[n], n == u.sel, lw, terms)
			}
		} else if i == 0 && u.progress == "" {
			empty := "  没有匹配的" + []string{"会话", "工作树"}[u.view]
			if u.guide != nil && len(u.input) > 0 {
				empty += "，试试更短的关键词"
			} else if u.week() {
				empty = "  近 7 天没有找到会话。按 Esc 返回，选 1 搜索所有项目。"
			}
			r.put(dim, empty, lw)
		}
		if u.wide() {
			r.bg = ""
			r.to(lw)
			r.put(dim, "│ ", 2)
			if i < len(side) {
				r.WriteString(side[i])
			}
		}
		lines = append(lines, r.String())
	}
	if rest := h - above - 1 - lh; !u.wide() && rest > 1 {
		r := u.cell()
		r.put(dim, strings.Repeat("─", w), w)
		lines = append(append(lines, r.String()), u.preview(w-2, rest-1, terms)...)
	}
	for len(lines) < h-1 {
		lines = append(lines, "")
	}
	lines = append(lines[:h-1], u.help(w))
	u.screen.draw(lines, min(w-1, 2+width(string(u.input[:u.cur]))), 1)
}

func (u *ui) tabs(w int) string {
	r := u.cell()
	if u.guide != nil {
		title := "本机搜索"
		if u.week() {
			title = "本项目近 7 天的会话 · 最多 20 条"
		}
		if len(u.found) > 0 {
			title += fmt.Sprintf("  %d/%d", u.sel+1, len(u.found))
		}
		r.put("1;"+accent, title, w)
		const hint = "   输入即筛选，回车恢复会话"
		if u.note != "" {
			r.put(dim, "  "+u.note, w-r.at)
		} else if r.at+width(hint) <= w {
			r.put("1", hint, w-r.at)
		}
		return r.String()
	}
	total := 0
	for _, n := range u.counts {
		total += n
	}
	for i, name := range []string{fmt.Sprintf(" 会话 %d ", total), fmt.Sprintf(" 工作树 %d ", len(u.all))} {
		style, from := dim, r.at
		if u.view == i {
			style = "1;7;" + accent
		}
		r.put(style, name, w-r.at)
		u.targets = append(u.targets, target{from, r.at, 0, func() {
			if u.view != i || u.in != nil {
				u.show(i, nil)
			}
		}})
		r.put("", " ", w-r.at)
	}
	if u.in != nil {
		style, icon := green, " ⎇ "
		if u.in.path == u.in.repo {
			style, icon = accent, " ◆ "
		}
		r.put(style, icon+place(u.in.path), w-r.at)
		r.put(dim, "  Esc 返回", w-r.at)
	}
	style, right := dim, first(u.note, u.progress)
	if right == "" && len(u.marked) > 0 {
		style, right = hot, fmt.Sprintf("已选 %d 个", len(u.marked))
	}
	if room := w - r.at - 2; right != "" && room > 8 {
		r.to(w - min(room, width(right)))
		r.put(style, right, room)
	}
	return r.String()
}

func (u *ui) prompt(w int) string {
	r := u.cell()
	r.put("1;"+accent, "❯ ", 2)
	if len(u.input) == 0 && u.guide != nil {
		r.put(dim, "输入关键词，例如 登录 白屏", w-2)
		return r.String()
	}
	if len(u.input) == 0 {
		r.put(dim, "关键词，或 agent:claude  dir:目录  date:<7d", w-2)
		return r.String()
	}
	for i, word := range strings.Split(string(u.input), " ") { // 认出来的筛选条件换个颜色
		style := ""
		if q := parseQuery(word, time.Now()); q.text == "" && len(q.rules) > 0 {
			style = green
		}
		if i > 0 {
			word = " " + word
		}
		r.put(style, word, w-r.at)
	}
	return r.String()
}

func (u *ui) chips(w int) string {
	r, now := u.cell(), u.agent()
	if s := u.suggest; s != nil {
		if len(s.options) > 0 {
			r.put(accent, fmt.Sprintf("Tab 接受 · ↑↓ %d/%d ", s.at+1, len(s.options)), w)
			r.put("1", s.options[s.at], w-r.at)
		}
		r.put(dim, "  "+s.status+"  Esc 取消", w-r.at)
		return r.String()
	}
	if u.week() {
		r.put(accent, "浏览清单时，对话留在本机", w)
		return r.String()
	}
	chip := func(name, label, color string) {
		if r.at+width(label)+1 >= w {
			return
		}
		from, style := r.at, color
		if name == now {
			style = "7;" + color
		}
		r.put(style, " "+label+" ", w-r.at)
		r.icon(name, from+1)
		u.targets = append(u.targets, target{from, r.at, 2, func() { u.only(name) }})
	}
	if u.guide != nil && w >= 48 {
		r.put(dim, "Shift-Tab 切换助手  ", 20)
	}
	chip("", "全部", dim)
	need := r.at
	for _, a := range agents {
		if n := u.counts[a.name]; n > 0 {
			need += width(u.badge(a.name)) + 3 + len(fmt.Sprint(n))
		}
	}
	for _, a := range agents {
		if n := u.counts[a.name]; n > 0 {
			label := u.badge(a.name)
			if u.guide == nil && need <= w {
				label += fmt.Sprintf(" %d", n)
			}
			chip(a.name, label, u.agentStyle(a.name))
		}
	}
	return r.String()
}

func (u *ui) here(dir string) bool {
	yes, ok := u.present[dir]
	if !ok {
		yes = exists(dir)
		u.present[dir] = yes
	}
	return yes
}

func (u *ui) rowStyle(r *cells, selected bool) {
	if selected {
		if r.bg = ";48;5;237"; u.light {
			r.bg = ";48;5;254"
		}
		if u.mono {
			r.bg = ""
		}
		r.put(accent, "▌", 1)
	} else {
		r.put("", " ", 1)
	}
}

// 状态 标题 agent 工作树或目录 时间
const agentWidth, timeWidth = 12, 10

func sessionColumns(w int) (agent, dir, where int) {
	where = 24
	if w < 60 {
		where = 0
	} else if w < 90 {
		where = 16
	}
	dir = w - timeWidth - 1 - where
	return dir - agentWidth, dir, where
}

func (u *ui) sessionRow(r *cells, s *session, selected bool, w int, terms []string) {
	u.rowStyle(r, selected)
	for _, p := range s.near {
		r.fuzzy = append(r.fuzzy, p.word)
	}
	_, running := u.live[s.id]
	switch {
	case u.marked[s.id] != nil:
		r.put(hot, "✓ ", 2)
	case running:
		r.put(green, "● ", 2)
	case s.archived():
		r.put(dim, "▪ ", 2)
	case !u.here(s.cwd):
		r.put(red, "✗ ", 2)
	default:
		r.put("", "  ", 2)
	}
	agent, dir, where := sessionColumns(w)
	title := agent - r.at
	style := ""
	if selected {
		style = "1"
	}
	if s.agent == "shell" { // 没有会话的工作树
		r.put(green, "⎇ ", 2)
		r.mark(style, hot, first(s.branch, place(s.cwd)), terms, title-3)
	} else {
		r.mark(style, hot, s.title, terms, title-1)
	}
	r.to(agent)
	if s.agent == "shell" {
		r.put(dim, "工作树", agentWidth-1)
	} else {
		r.agentColumn(s.agent)
	}
	if r.to(dir); where > 0 {
		u.where(r, s.cwd, where-1, terms)
	}
	r.to(w - 1 - width(since(s.t)))
	r.put(dim, since(s.t), timeWidth)
	r.to(w)
}

// 工作树写成绿色的 ⎇ 名字，已删的是红色；普通目录只有名字。当前项目的名字加粗，用主色
func (u *ui) where(r *cells, cwd string, max int, terms []string) {
	g, style, name := u.groupOf(cwd), dim, place(cwd)
	if g != nil && g.path != g.repo {
		if style = green; g.gone {
			style = red
		}
		r.put(style, "⎇ ", 2)
		max -= 2
		name = place(g.path)
	}
	if u.project != nil && u.project(cwd) {
		style = "1;" + accent
	}
	if w := width(name); w > max { // 结尾更能区分，截掉开头
		name = strings.TrimRight(fit(name, max), " ")
	}
	r.mark(style, hot, name, terms, max)
}

// 名字 仓库 分支 几个会话 时间
func (u *ui) groupRow(r *cells, g *group, selected bool, w int, terms []string) {
	u.rowStyle(r, selected)
	style, icon := green, "⎇ "
	if g.gone {
		style = red
	} else if g.path == g.repo {
		style, icon = accent, "◆ " // 主仓
	}
	r.put(style, icon, 2)
	const ago, count = 10, 12
	branch := max(0, (w-ago-count-4)*2/5)
	name := w - r.at - branch - count - ago - 1
	bold := ""
	if selected {
		bold = "1"
	}
	repo := filepath.Base(g.repo)
	if g.path == g.repo || g.repo == "" || strings.Contains(place(g.path), repo) {
		repo = ""
	}
	r.mark(bold, hot, place(g.path), terms, name-1)
	if repo != "" {
		r.put(dim, "  "+repo, w-branch-count-ago-2-r.at)
	}
	r.to(w - branch - count - ago - 1)
	r.mark(dim, hot, g.branch, terms, branch-1)
	r.to(w - count - ago - 1)
	switch n := len(g.sessions); {
	case g.gone && n == 0:
	case n == 0:
		r.put(dim, "无会话", count-1)
	default:
		r.put(accent, fmt.Sprintf("%d 个会话", n), count-1)
	}
	r.to(w - 1 - width(since(g.t)))
	r.put(dim, since(g.t), ago)
	r.to(w)
}

// 离现在多久；一周以前写日期
func since(ms int64) string {
	t := time.UnixMilli(ms)
	switch d := time.Since(t); {
	case ms == 0:
		return ""
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	case t.Year() == time.Now().Year():
		return t.Format("01-02")
	}
	return t.Format("2006-01-02")
}

func (u *ui) help(w int) string {
	if u.guide != nil {
		keys := [][2]string{{"Esc", "返回"}, {"↑↓", "预览"}, {"回车", "恢复会话"}}
		if u.week() {
			keys = append(keys, [2]string{"Ctrl-S", "设置助手总结"})
		}
		return u.keyHints(w, append(keys, [2]string{"Shift-↑↓", "滚动"}, [2]string{"Ctrl-Y", "联想"}))
	}
	keys := [][2]string{{"回车", "恢复"}, {"Esc", "退出"}, {"^Y", "联想"}}
	if u.view == 1 {
		keys[0][1] = "看里面的会话"
	}
	if canOpen() {
		if u.view == 0 {
			keys = append(keys, [2]string{"^O", "新窗口恢复"}, [2]string{"Tab", "多选"})
		} else {
			keys = append(keys, [2]string{"^O", "在新窗口打开"})
		}
	}
	keys = append(keys, [2]string{"^T", []string{"工作树", "会话"}[u.view]}, [2]string{"⇧Tab", "换 agent"})
	if jevURL != "" && u.view == 0 {
		keys = append(keys, [2]string{"^R", "Jev 重排"})
	}
	keys = append(keys, [2]string{"⇧↑↓", "滚动预览"})
	return u.keyHints(w, keys)
}

func (u *ui) keyHints(w int, keys [][2]string) string {
	r := u.cell()
	for _, k := range keys {
		if r.at+width(k[0]+k[1])+3 > w {
			break
		}
		r.put("1", " "+k[0], w-r.at)
		r.put(dim, " "+k[1]+" ", w-r.at)
	}
	return r.String()
}

func (u *ui) preview(w, h int, terms []string) []string {
	if u.sel >= u.rows() || w < 20 || h < 1 {
		return nil
	}
	var out, fuzzy []string
	add := func(style, s string, limit int, agent ...string) {
		for i, l := range wrap(s, w, limit) {
			r := u.side()
			r.fuzzy = fuzzy
			r.mark(style, hot, l, terms, w)
			if i == 0 && len(agent) > 0 {
				r.icon(agent[0], 0)
			}
			out = append(out, r.String())
		}
	}
	field := func(name, value, style string, agent ...string) {
		for i, l := range wrap(value, w-6, 4) {
			r := u.side()
			r.fuzzy = fuzzy
			if i == 0 {
				r.put(dim, name, 6)
			}
			r.to(6)
			if style == "" {
				r.mark(style, hot, l, terms, w-6)
			} else {
				r.put(style, l, w-6)
			}
			if i == 0 && len(agent) > 0 {
				r.icon(agent[0], 6)
			}
			out = append(out, r.String())
		}
	}
	rule := func(name string) {
		r := u.side()
		r.put(dim, "── "+name+" "+strings.Repeat("─", max(0, w-width(name)-4)), w)
		out = append(out, "", r.String())
	}
	failure := func(id string) { // 顶栏放不下完整的原因
		if why := u.failed[id]; why != "" {
			field("失败", why, red)
		}
	}
	if u.view == 1 {
		g := u.groups[u.sel]
		add("1", place(g.path), 2)
		failure(g.path)
		field("类型", map[bool]string{true: "主仓", false: "工作树"}[g.path == g.repo], green)
		field("目录", g.path, "")
		field("仓库", first(g.repo, "未知"), "")
		field("分支", first(g.branch, "未记录"), "")
		if g.gone {
			field("状态", "目录已删，恢复里面的会话时会重建", red)
		}
		if len(g.sessions) > 0 {
			rule(fmt.Sprintf("%d 个会话", len(g.sessions)))
		}
		for _, h := range g.sessions[:min(len(g.sessions), 200)] {
			s := h.seg.session(h.i)
			r := u.side()
			r.put(dim, since(s.t), 11)
			r.to(11)
			r.agentColumn(s.agent)
			r.to(23)
			r.mark("", hot, s.title, terms, w-23)
			out = append(out, r.String())
		}
		return u.window(out, h)
	}
	s := u.found[u.sel]
	matches := s.corrections()
	for _, m := range matches {
		fuzzy = append(fuzzy, lower(m.word))
	}
	turns := s.lastTurns(12)
	// A short exchange already shows the title and matches in context.
	compact := u.guide != nil && len(turns) > 0 && len(turns) <= 2 &&
		s.toolMatch == "" && len(s.prompts)+len(s.replies) <= 2*w && !strings.ContainsAny(s.prompts+s.replies, "\n")
	if !compact || turns[0].text != s.title {
		add("1", s.title, 3)
	}
	failure(s.id)
	for _, m := range matches {
		field("近似", m.typed+" → "+m.word, fuzzyStyle)
	}
	if note := s.semanticNote(); note != "" {
		field("语义", note, semanticStyle)
	}
	if s.agent == "shell" {
		field("类型", "工作树，还没有会话。回车在里面打开 shell", green)
	}
	details := func() {
		if s.agent != "shell" {
			field("会话", u.badge(s.agent)+"  "+s.id, u.agentStyle(s.agent), s.agent)
		}
		field("目录", first(s.cwd, "未记录"), "")
		field("分支", first(s.branch, "未记录"), "")
	}
	if u.guide == nil {
		details()
	}
	if note := u.status(s); note != "" {
		style := dim
		if _, ok := u.live[s.id]; ok {
			style = green
		} else if !u.here(s.cwd) {
			style = red
		}
		field("状态", note, style)
	}
	if hits := excerpts(s, strings.Join(slices.Concat(terms, fuzzy), " "), 4); !compact && len(hits) > 0 {
		rule("命中")
		for _, e := range hits {
			add("", e, 4)
		}
	}
	if len(turns) > 0 {
		if !compact {
			rule("最近的对话")
		}
		for _, t := range turns {
			agent := s.agent
			name, style, limit := u.badge(agent), u.agentStyle(agent), 12
			if t.mine {
				agent = ""
				name, style, limit = "你", accent, 6
			}
			if compact {
				add("", name+"："+t.text, limit, agent)
				continue
			}
			r := u.side()
			r.put("1;"+style, name, w)
			r.icon(agent, 0)
			out = append(out, r.String())
			cut := wrap(strings.TrimSpace(t.text), w, limit+1)
			for i, l := range cut[:min(len(cut), limit)] {
				if i == limit-1 && len(cut) > limit {
					l += " …"
				}
				add("", l, 1)
			}
			out = append(out, "")
		}
	}
	if u.guide != nil {
		details()
	}
	return u.window(out, h)
}

// 预览里的一行
func (u *ui) side() *cells {
	r := u.cell()
	if u.wide() {
		r.off = u.listWidth() + 2
	}
	return r
}

func (u *ui) window(out []string, h int) []string {
	u.scroll = max(0, min(u.scroll, len(out)-h))
	return out[u.scroll:min(len(out), u.scroll+h)]
}

type turn struct {
	mine bool
	text string
}

func (s *session) lastTurns(n int) (out []turn) {
	p, r := s.prompts, s.replies
	for b := s.turns; len(b) > 0; {
		v, size := binary.Uvarint(b)
		if size <= 0 {
			break
		}
		b = b[size:]
		from := &r
		if v&1 == 1 {
			from = &p
		}
		end := min(int(v>>1), len(*from))
		out = append(out, turn{v&1 == 1, (*from)[:end]})
		*from = strings.TrimPrefix((*from)[end:], "\n\n")
	}
	return last(out, n)
}

// 目录已删的会话要跑 git 才知道能不能重建，放到后台算
func (u *ui) status(s *session) string {
	if _, ok := u.live[s.id]; u.guide != nil || ok || u.here(s.cwd) && !s.archived() || s.agent == "shell" {
		note, _ := status(u.x, s, u.live)
		return note
	}
	note, ok := u.notes[s.id]
	if !ok {
		u.notes[s.id] = "目录已删，正在看能不能重建…"
		x := u.x
		go func() {
			note, err := status(x, s, nil)
			if err != nil {
				note = err.Error()
			}
			u.post <- func() { u.notes[s.id] = note }
		}()
		return u.notes[s.id]
	}
	return note
}
