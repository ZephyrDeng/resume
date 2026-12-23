// resume：按关键词找回 claude / codex / pi / agy 会话，并回到它的工作树继续。
package main

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime/debug"
	"slices"
	"strconv"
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
		if !slices.Contains([]string{"--help", "--version", "--skill", "--json", "--show", "-o", "--hook", "--rows", "--jev-rows", "--auto-rank", "--ranked", "--preview"}, a) {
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
		return rows(db, q, live, nil, cmd == "--jev-rows")
	case "--auto-rank":
		return autoRank(db, q)
	case "--ranked": // 第一个参数是 Jev 排好的行号
		json.Unmarshal([]byte(os.Getenv(liveEnv)), &live)
		return rows(db, strings.Join(words[1:], " "), live, strings.Split(words[0], ","), false)
	case "--preview":
		json.Unmarshal([]byte(os.Getenv(liveEnv)), &live)
		return show()
	}

	indexed, asked := make(chan struct{}), make(chan struct{})
	go func() {
		live = liveSessions(db, indexed) // 问 Rex 约 0.1 秒，和下面两步同时做
		close(asked)
	}()
	if err := refresh(db); err != nil {
		return err
	}
	close(indexed)
	if err := refreshTrees(db); err != nil {
		return err
	}
	waitLive := func() map[string]pane { <-asked; return live }
	interactive := term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
	switch {
	case cmd == "-o":
		return openAll(db, words, waitLive(), true)
	case cmd == "--show":
		<-asked
		return show()
	case cmd == "" && interactive:
		return pick(db, q, waitLive)
	}
	return list(db, q, waitLive, cmd == "--json")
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

func list(db *sql.DB, q string, waitLive func() map[string]pane, asJSON bool) error {
	found, err := search(db, q, jevCandidates)
	if err != nil {
		return err
	}
	live := waitLive()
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
func rows(db *sql.DB, q string, live map[string]pane, ranked []string, jev bool) error {
	found, err := search(db, q, 300)
	if err != nil {
		return err
	}
	note := ""
	if ranked != nil {
		note = "已由 Jev 重排  |  "
		at := func(s *session) int {
			if i := slices.Index(ranked, strconv.FormatInt(s.row, 10)); i >= 0 {
				return i
			}
			return len(ranked)
		}
		slices.SortStableFunc(found, func(a, b *session) int { return at(a) - at(b) })
	}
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

// 选择器在每次按键后放到后台跑，再按键就会被杀掉。停顿够久才问 Jev，然后把要执行的动作打印给 fzf
func autoRank(db *sql.DB, q string) error {
	wait, err := time.ParseDuration(jevDelay)
	if err != nil || !jevWorthwhile(q) {
		return err
	}
	time.Sleep(wait)
	found, err := search(db, q, 300)
	if err != nil || len(found) < 2 {
		return err
	}
	if err := rerank(db, q, found); err != nil {
		fmt.Println("change-footer:Jev 不可用，按本地排序（" + cut(oneLine(err.Error()), 60) + "）")
		return nil
	}
	var ids []string
	for _, s := range found[:min(len(found), jevCandidates)] {
		ids = append(ids, strconv.FormatInt(s.row, 10))
	}
	me, err := quotedSelf()
	fmt.Println("reload:" + me + " --ranked -- " + strings.Join(ids, ",") + " {q}")
	return err
}

func quotedSelf() (string, error) {
	exe, err := os.Executable()
	return "'" + strings.ReplaceAll(exe, "'", `'\''`) + "'", err
}

var marksWithin = 300 * time.Millisecond

// Rex 要 0.1 秒左右才答得出哪些会话在跑。列表不等它，答完再经 socket 让 fzf 执行 reload，补上标记。
// 超过 within 就等下次按键再补：那时人可能已经在挑了，列表不能在手底下变
func markRunning(sock, reload string, within time.Duration, waitLive func() map[string]pane) {
	start, live := time.Now(), waitLive()
	state, _ := json.Marshal(live)
	os.Setenv(liveEnv, string(state))
	for len(live) > 0 && time.Since(start) < within {
		c, err := net.Dial("unix", sock)
		if err != nil { // fzf 还没开始听
			time.Sleep(5 * time.Millisecond)
			continue
		}
		defer c.Close()
		fmt.Fprintf(c, "POST / HTTP/1.1\r\nContent-Length: %d\r\nX-Api-Key: %s\r\n\r\n%s", len(reload), os.Getenv("FZF_API_KEY"), reload)
		io.Copy(io.Discard, c)
		return
	}
}

func pick(db *sql.DB, q string, waitLive func() map[string]pane) error {
	me, err := quotedSelf()
	if err != nil {
		return err
	}
	auto, within := jevURL != "" && jevDelay != "manual", marksWithin
	if auto {
		wait, err := time.ParseDuration(jevDelay)
		if err != nil || wait < 0 {
			return fmt.Errorf("RESUME_JEV_DELAY=%s 不对，要写成 300ms、1s 这样的时间，或 manual", jevDelay)
		}
		within = min(within, wait) // 补标记会换回本地排序，所以要赶在 Jev 重排之前
	}
	reload := "reload:" + me + " --rows -- {q}"
	refill := reload
	args := []string{"--disabled", "--multi", "--query", q, "--delimiter", "\t", "--with-nth", "2..", "--header-lines", "1",
		"--with-shell", "sh -c", // 默认用 $SHELL：每次按键都要读一遍 .zshenv，而且 fish 的引号规则不同
		"--expect", "ctrl-o", "--layout", "reverse", "--prompt", "找会话 > ",
		"--preview", me + " --preview -- {1} {q}", "--preview-window", "down,55%,wrap"}
	if jevURL != "" { // 不用 reload-sync：fzf 0.76 有时会漏刷新首行，看不到「已由 Jev 重排」
		args = append(args, "--bind", "ctrl-r:bg-cancel+change-footer()+reload:"+me+" --jev-rows -- {q}")
	}
	if auto { // 先显示本地排序，停顿后 Jev 在后台重排，答完再换上
		refill = "bg-cancel+change-footer()+bg-transform(" + me + " --auto-rank -- {q})+" + refill
		// 开始移动或勾选就取消重排，免得列表在手底下变了，回车恢复错会话
		for key, action := range map[string]string{"up": "up", "down": "down", "ctrl-k": "up", "ctrl-j": "down", "ctrl-p": "up", "ctrl-n": "down",
			"page-up": "page-up", "page-down": "page-down", "tab": "toggle-down", "btab": "toggle-up", "scroll-up": "up", "scroll-down": "down", "left-click": "ignore"} {
			args = append(args, "--bind", key+":bg-cancel+"+action)
		}
	}
	args = append(args, "--bind", "start:"+refill, "--bind", "change:"+refill)
	dir, _ := os.MkdirTemp("", "resume-")
	defer os.RemoveAll(dir)
	sock := dir + "/fzf.sock"
	if dir != "" && len(sock) < 104 { // macOS 对 socket 路径长度的上限。听不了也能用，标记等下次按键再补
		args = append(args, "--listen="+sock)
	}
	opts, err := fzf.ParseOptions(true, args)
	if err != nil {
		return err
	}
	var out []string
	opts.Printer = func(s string) { out = append(out, s) }
	go markRunning(sock, reload, within, waitLive)
	_, err = fzf.Run(opts)
	os.RemoveAll(dir) // 下面可能直接换成 agent 进程，defer 不会执行
	if err != nil {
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
	return openAll(db, ids, waitLive(), out[0] == "ctrl-o" || len(ids) > 1)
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
