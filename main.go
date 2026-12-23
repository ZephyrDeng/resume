// resume：按关键词找回 claude / codex / pi / agy 会话，并回到它的工作树继续。
package main

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	fzf "github.com/junegunn/fzf/src"
	"golang.org/x/term"
)

const usage = `resume [关键词…]          找会话；匹配标题、路径、分支、对话正文，记错个别词也能找到
resume -o <id>…           在 Rex 新窗口恢复，id 可只写前几位

给 agent 和脚本用，不会打开选择器：
resume --json [关键词…]   前 20 条结果，输出 JSON 数组；没有结果是 []
resume --show <id> [关键词…]  一个会话的目录、分支、恢复方式、命中原文、最近几句
resume --skill            打印内置的 agent skill（SKILL.md）

终端里打开选择器：回车 在当前终端恢复 · Tab 多选 · Ctrl-O 在 Rex 新窗口恢复 · Ctrl-R 让 Jev 重排
输出被重定向时直接打印前 20 条；关键词以 - 开头时，前面加 --`

//go:embed skills/resume-session/SKILL.md
var skill string

const liveEnv = "RESUME_LIVE" // 选择器把在跑的会话传给每次按键的回调，省得反复问 Rex

func main() {
	if err := cli(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func cli(args []string) error {
	cmd, words := "", []string{}
	for i, a := range args {
		if a == "--" {
			words = append(words, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") {
			words = append(words, a)
			continue
		}
		if a == "-h" {
			a = "--help"
		}
		if !slices.Contains([]string{"--help", "--version", "--skill", "--json", "--show", "-o", "--hook", "--rows", "--jev-rows", "--preview"}, a) {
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
	case "-o", "--show", "--preview":
		if len(words) == 0 {
			return errors.New("缺少会话 id")
		}
	}
	db, err := openIndex()
	if err != nil {
		return err
	}
	defer db.Close()

	var live map[string]pane
	q := strings.Join(words, " ")
	show := func() error {
		text, err := preview(db, words[0], strings.Join(words[1:], " "), live)
		if err == nil {
			fmt.Println(text)
		}
		return err
	}
	switch cmd { // 选择器每次按键都会调用，跳过更新索引
	case "--rows", "--jev-rows":
		json.Unmarshal([]byte(os.Getenv(liveEnv)), &live)
		return rows(db, q, live, cmd == "--jev-rows")
	case "--preview":
		json.Unmarshal([]byte(os.Getenv(liveEnv)), &live)
		return show()
	}

	if err := refresh(db); err != nil {
		return err
	}
	if err := refreshTrees(db); err != nil {
		return err
	}
	live = liveSessions(db)
	switch {
	case cmd == "-o":
		return openAll(db, words, live, true)
	case cmd == "--show":
		return show()
	case cmd == "" && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())):
		return pick(db, q, live)
	}
	return list(db, q, live, cmd == "--json")
}

func openAll(db *sql.DB, ids []string, live map[string]pane, inWindow bool) error {
	for _, id := range ids {
		s, err := byID(db, id)
		if err != nil {
			return err
		}
		if err := resume(db, s, live, inWindow); err != nil {
			return err
		}
	}
	return nil
}

// --json 的一条结果，字段名是对外约定
type item struct {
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

func list(db *sql.DB, q string, live map[string]pane, asJSON bool) error {
	found, err := search(db, q, jevCandidates)
	if err != nil {
		return err
	}
	found = slices.DeleteFunc(found, func(s *session) bool { return self(s.id, live) })
	if len(found) == 0 && !asJSON {
		fmt.Println("没有匹配的会话")
		os.Exit(1)
	}
	if jevWorthwhile(q) {
		if err := rerank(db, q, found); err != nil {
			fmt.Fprintf(os.Stderr, "Jev 不可用，按本地排序：%v\n", err)
		}
	}
	found = found[:min(len(found), 20)]
	if asJSON {
		items := []item{} // 没有结果时输出 []，不是 null
		for _, s := range found {
			if err := s.load(db); err != nil {
				return err
			}
			if s.agent == "shell" {
				s.file = "" // 没有会话的工作树
			}
			items = append(items, item{s.id, s.agent, state(s, live), time.UnixMilli(s.t).Format(time.RFC3339), s.title, s.cwd, s.branch, s.file,
				append([]string{}, excerpts(s, q, 2)...)})
			s.prompts, s.replies = "", ""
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
		if shown {
			continue
		}
		if err := s.load(db); err != nil {
			return err
		}
		for _, e := range excerpts(s, q, 2) {
			fmt.Println("    " + e)
		}
	}
	return nil
}

// 选择器的内容：首行是固定在顶部的说明，其余每行「id<Tab>展示文字」
func rows(db *sql.DB, q string, live map[string]pane, jev bool) error {
	found, err := search(db, q, 300)
	if err != nil {
		return err
	}
	note := ""
	if jev {
		note = "已由 Jev 重排  |  "
		if err := rerank(db, q, found); err != nil {
			note = "Jev 不可用，按本地排序（" + cut(oneLine(err.Error()), 60) + "）  |  "
		}
	}
	var out strings.Builder
	help := "回车 恢复"
	if hasRex() {
		help += " · Tab 多选 · Ctrl-O 新窗口"
	}
	if jevURL != "" {
		help += " · Ctrl-R Jev 重排"
	}
	out.WriteString("\t" + note + help + "\n")
	for _, s := range found {
		out.WriteString(s.id + "\t" + line(s, live) + "\n")
	}
	_, err = io.WriteString(os.Stdout, out.String())
	return err
}

func pick(db *sql.DB, q string, live map[string]pane) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	me := "'" + strings.ReplaceAll(exe, "'", `'\''`) + "'"
	args := []string{"--disabled", "--multi", "--query", q, "--delimiter", "\t", "--with-nth", "2..", "--header-lines", "1",
		"--expect", "ctrl-o", "--layout", "reverse", "--prompt", "找会话 > ",
		"--bind", "start:reload:" + me + " --rows -- {q}", "--bind", "change:reload:" + me + " --rows -- {q}",
		"--preview", me + " --preview -- {1} {q}", "--preview-window", "down,55%,wrap"}
	if jevURL != "" {
		args = append(args, "--bind", "ctrl-r:reload-sync:"+me+" --jev-rows -- {q}")
	}
	if jevWorthwhile(q) { // 先显示本地排序，Jev 答完再换上
		args = append(args, "--bind", "load:unbind(load)+reload-sync:"+me+" --jev-rows -- {q}")
	}
	opts, err := fzf.ParseOptions(true, args)
	if err != nil {
		return err
	}
	state, err := json.Marshal(live)
	if err != nil {
		return err
	}
	os.Setenv(liveEnv, string(state))
	var out []string
	opts.Printer = func(s string) { out = append(out, s) }
	if _, err := fzf.Run(opts); err != nil {
		return err
	}
	if len(out) < 2 { // 第一项是按下的键；没有选中任何会话
		return nil
	}
	var ids []string
	for _, l := range out[1:] {
		id, _, _ := strings.Cut(l, "\t")
		ids = append(ids, id)
	}
	return openAll(db, ids, live, out[0] == "ctrl-o" || len(ids) > 1)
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
