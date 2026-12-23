package main

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

func git(repo string, args ...string) (stdout, stderr string, err error) {
	var out, errOut strings.Builder
	c := exec.Command("git", append([]string{"-C", repo}, args...)...)
	c.Stdout, c.Stderr = &out, &errOut
	c.Env = append(os.Environ(), "LC_ALL=C") // 下面要认报错里的英文
	err = c.Run()
	return strings.TrimSpace(out.String()), strings.TrimSpace(errOut.String()), err
}

var linkedTree = regexp.MustCompile(`(?m)^gitdir: (.*)/\.git/worktrees/`)

// 从目录往上找 .git；linked worktree 的 .git 是文件，指回主仓
func mainRepo(dir string) string {
	for d := dir; len(d) > 1; d = filepath.Dir(d) {
		st, err := os.Stat(d + "/.git")
		if err != nil {
			continue
		}
		if st.IsDir() {
			return d
		}
		b, _ := os.ReadFile(d + "/.git")
		if m := linkedTree.FindSubmatch(b); m != nil {
			return string(m[1])
		}
		return ""
	}
	return ""
}

// 目录没了时去哪继续；tree 不为空表示要先在那里从 ref 重建工作树
type spot struct {
	dir, repo, tree, ref string
	detach               bool
}

var (
	rexTree  = regexp.MustCompile(`^(.*)/\.rex-worktrees/([^/]+)`)
	orcaTree = regexp.MustCompile(`/orca/workspaces/([^/]+)`)
	fullSHA  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	refName  = regexp.MustCompile(`^refs/(heads|remotes/origin)/`)
)

// 能确定分支就按原路径重建工作树，否则退到主仓，再否则退到家目录
func locate(db *sql.DB, s *session) (spot, error) {
	tree := ""
	if m := treePath.FindStringSubmatch(s.cwd); m != nil {
		if tree = m[1]; exists(tree) {
			return spot{dir: tree}, nil
		}
	}
	notes, err := openNotes()
	if err != nil {
		return spot{}, err
	}
	defer notes.Close()
	rows, err := notes.Query("SELECT repo, branch, sha FROM n WHERE id=?1 OR cwd=?2 OR cwd=?3 ORDER BY id=?1 DESC, t DESC", s.id, s.cwd, tree)
	if err != nil {
		return spot{}, err
	}
	defer rows.Close()
	var repo string
	var branches, shas []string // 按可信程度排
	for rows.Next() {
		var r, b, c string
		if err := rows.Scan(&r, &b, &c); err != nil {
			return spot{}, err
		}
		if repo == "" && exists(r+"/.git") {
			repo = r
		}
		branches, shas = append(branches, b), append(shas, c)
	}
	if m := rexTree.FindStringSubmatch(s.cwd); repo == "" && m != nil {
		repo = mainRepo(m[1] + "/" + m[2])
	}
	if m := orcaTree.FindStringSubmatch(s.cwd); repo == "" && m != nil {
		dirs, err := liveDirs(db)
		if err != nil {
			return spot{}, err
		}
		for _, d := range dirs {
			if r := mainRepo(d); filepath.Base(r) == m[1] {
				repo = r
				break
			}
		}
	}
	if repo == "" {
		repo = mainRepo(s.cwd)
	}
	if repo == "" {
		return spot{dir: home}, nil
	}
	if tree == "" {
		return spot{dir: repo}, nil
	}

	// 分支依次用：hook 记下的、会话自己记的、同目录其他会话的、目录名（习惯写成「任务-分支名」）
	branches = append(branches, s.branch)
	same, err := db.Query("SELECT branch FROM s WHERE cwd=? ORDER BY t DESC", s.cwd)
	if err != nil {
		return spot{}, err
	}
	defer same.Close()
	for same.Next() {
		var b string
		if err := same.Scan(&b); err != nil {
			return spot{}, err
		}
		branches = append(branches, b)
	}
	refs, _, _ := git(repo, "for-each-ref", "--format=%(refname)", "refs/heads", "refs/remotes/origin")
	have := map[string]bool{}
	var named []string
	for _, r := range strings.Fields(refs) {
		r = refName.ReplaceAllString(r, "")
		if r == "HEAD" || have[r] {
			continue
		}
		have[r] = true
		if l := filepath.Base(r); len(l) > 3 && strings.HasSuffix("-"+filepath.Base(tree), "-"+l) {
			named = append(named, r)
		}
	}
	slices.SortStableFunc(named, func(a, b string) int { return len(b) - len(a) })
	for _, b := range append(branches, named...) {
		if have[b] {
			return spot{dir: s.cwd, repo: repo, tree: tree, ref: b}, nil
		}
	}
	for _, c := range shas {
		if fullSHA.MatchString(c) {
			if _, _, err := git(repo, "cat-file", "-e", c); err == nil {
				return spot{dir: s.cwd, repo: repo, tree: tree, ref: c, detach: true}, nil
			}
		}
	}
	return spot{dir: repo}, nil
}

// 让会话文件和目录就位
func prepare(db *sql.DB, s *session) error {
	if s.archived() {
		if !exists(s.file) {
			return fmt.Errorf("会话在归档盘上，请先接上移动硬盘：%s", s.file)
		}
		to := local[s.agent] + strings.TrimPrefix(s.file, archive+"/"+s.agent)
		if !exists(to) {
			if err := copyFile(s.file, to); err != nil {
				return err
			}
		}
		s.file = to
	}
	if exists(s.cwd) {
		return nil
	}
	sp, err := locate(db, s)
	if err != nil {
		return err
	}
	if sp.tree == "" {
		fmt.Fprintf(os.Stderr, "原目录已删且无法重建，改在 %s 打开\n", sp.dir)
		s.cwd = sp.dir
		return nil
	}
	add := func(flags ...string) (string, error) {
		_, msg, err := git(sp.repo, append(append([]string{"worktree", "add"}, flags...), sp.tree, sp.ref)...)
		return msg, err
	}
	var flags []string
	if sp.detach {
		flags = []string{"--detach"}
	}
	msg, err := add(flags...)
	if err != nil && strings.Contains(msg, "already registered") { // 目录是直接删掉的，登记还在
		flags = append(flags, "-f")
		msg, err = add(flags...)
	}
	if err != nil && (strings.Contains(msg, "already used") || strings.Contains(msg, "already checked out")) { // 分支正被别的工作树占用
		msg, err = add(append(flags, "--detach")...)
	}
	if err != nil {
		return fmt.Errorf("重建工作树失败：%s", msg)
	}
	fmt.Fprintf(os.Stderr, "已重建工作树 %s（%s）\n", sp.tree, sp.ref)
	s.cwd = sp.dir
	return os.MkdirAll(s.cwd, 0o755) // 会话可能开在工作树里未跟踪的子目录
}

// 先写临时文件再改名，中途断开不会留下半截会话
func copyFile(from, to string) error {
	st, err := os.Stat(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(to), ".resume-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = io.Copy(tmp, in)
	if err = errors.Join(err, tmp.Close(), os.Chtimes(tmp.Name(), st.ModTime(), st.ModTime())); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), to)
}

func command(s *session) []string {
	switch s.agent {
	case "claude":
		if s.yolo {
			return []string{"claude", "--resume", s.id, "--dangerously-skip-permissions"}
		}
		return []string{"claude", "--resume", s.id}
	case "codex":
		return []string{"codex", "resume", s.id}
	case "pi":
		return []string{"pi", "--session", s.file}
	case "agy":
		return []string{"agy", "--conversation", s.id}
	}
	return []string{envOr("SHELL", "/bin/sh"), "-l"}
}

func hasRex() bool { _, err := exec.LookPath("rex"); return err == nil }

func rex(args ...string) error {
	c := exec.Command("rex", args...)
	c.Stderr = os.Stderr
	return c.Run()
}

func resume(db *sql.DB, s *session, live map[string]pane, inWindow bool) error {
	if p, ok := live[s.id]; ok {
		if err := rex("focus", "-s", p.Block, p.Block); err != nil {
			return err
		}
		fmt.Printf("正在跑：Rex「%s」，已聚焦到它的 pane\n", p.Where)
		return nil
	}
	if inWindow && !hasRex() {
		return fmt.Errorf("开新窗口需要 Rex（https://www.superlogical.com/rex/docs）。没有的话，在终端运行 resume %s，回车恢复", s.id)
	}
	if err := prepare(db, s); err != nil {
		return err
	}
	if inWindow {
		label := cut(s.title, 24)
		args := []string{"new"}
		if b := os.Getenv("REX_BLOCK"); b != "" {
			args = []string{"window", "new", "-s", b, "--focus=false"}
		}
		if err := rex(append(append(args, "-c", s.cwd, "--keep-open", label, "--"), command(s)...)...); err != nil {
			return err
		}
		fmt.Printf("已在 Rex 新窗口恢复：%s（%s）\n", label, s.cwd)
		return nil
	}
	// 用 exec 替换自己，Rex 才能认出前台程序是 agent
	if err := os.Chdir(s.cwd); err != nil {
		return err
	}
	os.Setenv("PWD", s.cwd)
	os.Unsetenv(liveEnv)
	return syscall.Exec("/usr/bin/env", append([]string{"env"}, command(s)...), os.Environ())
}
