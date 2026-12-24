// resume：按关键词找回各家编程 agent 的会话，并回到它的工作树继续。
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"golang.org/x/term"
)

const usage = `resume [关键词…]          找会话；匹配标题、路径、分支、对话正文，记错或拼错个别词也能找到
resume -o <id>…           在新窗口恢复，id 可只写前几位

关键词里可以写筛选条件：
agent:claude,codex  -agent:pi      dir:backend,!test  branch:feat,!wip
tool:bash   type:tool git status
date:today  yesterday  week  month  <2d  >1w（单位 m h d w mo y）

给 agent 和脚本用，不会打开选择器：
resume --json [关键词…]   前 20 条结果，输出 JSON 数组；没有结果是 []
resume --show <id> [关键词…]  一个会话的目录、分支、恢复方式、命中原文、最近几句
resume --rename [apply|new|watch]  默认预览 Rex，apply --rename-only 只改名，--terminal 指定终端
resume --rename --help    模型补名（--model haiku 或 pi:提供方/模型ID）、终端、迁移和清理选项
resume --images [--session ID] [--refresh] [--json] [--ocr] [--describe] [--semantic] [--similar FILE] [关键词…]
resume --update [check|rollback]  更新独立安装或检查版本、回滚
resume --completion bash|zsh|fish
resume --saved list|save|edit|delete|run [名称] [条件…|--json]
resume --skill            打印内置的 agent skill（SKILL.md）

选择器中 Ctrl-Y 开启联想，↑↓ 选择，Tab 接受，Esc 取消。普通 Tab 多选。
输出被重定向时直接打印前 20 条；要搜以 - 开头的词，前面加 --`

//go:embed skills/resume-session/SKILL.md
var skill string

func main() {
	if err := cli(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func cli(args []string) error {
	if len(args) > 0 && args[0] == "--rename" {
		return organize(args[1:])
	}
	if len(args) > 0 {
		switch args[0] {
		case "--images":
			return imageCommand(args[1:])
		case "--update":
			return update(args[1:])
		case "--saved":
			return saved(args[1:])
		case "--completion":
			return completion(args[1:])
		}
	}
	cmd, words := "", []string{}
	for i, a := range args {
		if a == "--" {
			words = append(words, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || strings.HasPrefix(a, "-agent:") || strings.HasPrefix(a, "-dir:") || strings.HasPrefix(a, "-branch:") || strings.HasPrefix(a, "-type:") || strings.HasPrefix(a, "-tool:") || strings.HasPrefix(a, "-date:") {
			words = append(words, a)
			continue
		}
		if a == "-h" {
			a = "--help"
		}
		if !slices.Contains([]string{"--help", "--version", "--skill", "--json", "--show", "-o", "--hook"}, a) {
			return fmt.Errorf("不认识的选项 %s（要搜它就写成 -- %s）\n\n%s", a, a, usage)
		}
		if cmd != "" && cmd != a {
			return fmt.Errorf("%s 和 %s 不能一起用", cmd, a)
		}
		cmd = a
	}
	switch cmd {
	case "--help":
		fmt.Println(usage)
		return nil
	case "--version":
		if b, ok := debug.ReadBuildInfo(); ok {
			fmt.Println(b.Main.Version)
		}
		return nil
	case "--skill":
		fmt.Print(skill)
		return nil
	case "--hook":
		hook()            // 记录失败不能影响 agent
		fmt.Println("{}") // agy 要求 stdout 是 JSON
		return nil
	case "-o", "--show":
		if len(words) == 0 {
			return errors.New("缺少会话 id")
		}
	}
	backgroundUpdate()
	x, err := openIndex()
	if err != nil {
		return err
	}
	q := strings.Join(words, " ")
	if cmd == "" && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) {
		return pick(x, q)
	}

	// 检查有没有新会话要一会儿，同时先按现有的索引搜；多数时候什么都没变，结果就能直接用
	type result struct {
		x     *index
		found []*session
		err   error
	}
	find := func(x *index) (r result) {
		c, noted := findTrees(x), make(chan error, 1)
		go func() { noted <- c.note() }()
		r.x = x.withIdle(c)
		if cmd == "" || cmd == "--json" {
			r.found = r.x.searchMode(parseQuery(q, time.Now()), jevCandidates, false)
		}
		r.err = <-noted
		return
	}
	early, asked := make(chan result, 1), make(chan map[string]running, 1)
	go func() { early <- find(x) }()
	go func() { asked <- liveSessions(x.newest) }()
	now, err := x.refresh(nil)
	if err != nil {
		return err
	}
	r, live := <-early, <-asked
	if now != x {
		r, live = find(now), liveSessions(now.newest)
	}
	if r.err != nil {
		return r.err
	}
	switch cmd {
	case "-o":
		return openAll(r.x, words, live, true)
	case "--show":
		text, err := show(r.x, words[0], strings.Join(words[1:], " "), live)
		if err == nil {
			fmt.Println(text)
		}
		return err
	}
	return list(r.found, parseQuery(q, time.Now()).text, live, cmd == "--json")
}

func openAll(x *index, ids []string, live map[string]running, inWindow bool) error {
	for _, id := range ids {
		s, err := x.byID(id)
		if err != nil {
			return err
		}
		if err := resume(x, s, live, inWindow); err != nil {
			return err
		}
	}
	return nil
}

// --json 的一条结果，字段名是对外约定
type item struct {
	Kind     string   `json:"kind"` // session，或没有会话的 worktree
	ID       string   `json:"id"`
	Agent    string   `json:"agent"`
	State    string   `json:"state"`
	Time     string   `json:"time"`
	Title    string   `json:"title"`
	Cwd      string   `json:"cwd"`
	Branch   string   `json:"branch"`
	File     string   `json:"file"`
	Excerpts []string `json:"excerpts"`
}

func list(found []*session, q string, live map[string]running, asJSON bool) error {
	found = slices.DeleteFunc(found, func(s *session) bool { return self(s.id, live) })
	if len(found) == 0 && !asJSON {
		fmt.Println("没有匹配的会话")
		os.Exit(1)
	}
	if jevWorthwhile(q) {
		if err := rerank(context.Background(), q, found); err != nil {
			fmt.Fprintf(os.Stderr, "Jev 不可用，按本地排序：%v\n", err)
		}
	}
	found = found[:min(len(found), 20)]
	if asJSON {
		items := []item{} // 没有结果时输出 []，不是 null
		for _, s := range found {
			kind, file := "session", s.file
			if s.agent == "shell" {
				kind, file = "worktree", ""
			}
			items = append(items, item{kind, s.id, s.agent, state(s, live), time.UnixMilli(s.t).Format(time.RFC3339), s.title, s.cwd, s.branch, file,
				append([]string{}, excerpts(s, q, 2)...)})
		}
		out := json.NewEncoder(os.Stdout)
		out.SetEscapeHTML(false)
		return out.Encode(items)
	}
	for _, s := range found {
		fmt.Println(line(s, live))
		if s.id == s.cwd {
			fmt.Println("    " + s.id)
		} else {
			fmt.Println("    " + s.id + "  " + s.cwd)
		}
		// 标题和路径看不出为什么命中时，附上原文
		head, shown := lower(s.title+"\n"+s.cwd+"\n"+s.branch), true
		for _, t := range strings.Fields(lower(q)) {
			shown = shown && strings.Contains(head, t)
		}
		if shown && s.toolMatch == "" {
			continue
		}
		for _, e := range excerpts(s, q, 2) {
			fmt.Println("    " + e)
		}
	}
	return nil
}

// 这个 agent 在这个目录里、since 之后还有活动的会话，最近的在前
func (x *index) newest(agent, cwd string, since time.Time) (ids []string) {
	var found []hit
	for _, s := range x.segs {
		for i := range s.sessions {
			if !s.dead[i] && !s.is(i, isHidden) && s.time(i) >= since.UnixMilli() && text(s.field(i, fAgent)) == agent && text(s.field(i, fCwd)) == cwd {
				found = append(found, hit{slot: slot{s, i}, t: s.time(i)})
			}
		}
	}
	slices.SortFunc(found, newer)
	for _, h := range found {
		ids = append(ids, text(h.seg.field(h.i, fID)))
	}
	return
}

// pi 扩展和 agy hook 在会话开始、每轮结束时调用，stdin 是它们给的 JSON
func hook() {
	var d struct {
		SessionID      string `json:"session_id"`
		ConversationID string
		Cwd            string
		WorkspacePaths []string
	}
	if json.NewDecoder(os.Stdin).Decode(&d) != nil {
		return
	}
	id, cwd := first(d.SessionID, d.ConversationID), d.Cwd
	if cwd == "" && len(d.WorkspacePaths) > 0 {
		cwd = d.WorkspacePaths[0]
	}
	if id == "" || cwd == "" {
		return
	}
	recordRunning(id)
	repo := mainRepo(cwd)
	if repo == "" {
		return
	}
	sha, _, _ := git(cwd, "rev-parse", "-q", "--verify", "HEAD")
	branch, _, _ := git(cwd, "branch", "--show-current")
	notes, err := openNotes()
	if err != nil {
		return
	}
	defer notes.Close()
	notes.Exec(putNote, id, cwd, repo, branch, sha, time.Now().UnixMilli())
}
