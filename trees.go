package main

import (
	"bytes"
	"database/sql"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// 工作树删掉后要靠分支重建，pi 和 agy 又不记分支，所以另存一份。它无法从别处重建，不放在 .cache 里
func openNotes() (*sql.DB, error) {
	file := home + "/.local/share/resume/notes.db"
	// 首次切换 WAL 时，多个连接同时升级读锁会直接返回 SQLITE_BUSY。
	unlock, err := waitFileLock(file + ".lock")
	if err != nil {
		return nil, err
	}
	defer unlock()
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: file, RawQuery: "_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_txlock=immediate"}).String())
	if err != nil {
		return nil, err
	}
	if _, err = db.Exec(`
  CREATE TABLE IF NOT EXISTS n(id TEXT PRIMARY KEY, cwd TEXT, repo TEXT, branch TEXT, sha TEXT, t INTEGER);
  CREATE TABLE IF NOT EXISTS projects(agent TEXT, id TEXT, common TEXT, origin TEXT, PRIMARY KEY(agent,id)) WITHOUT ROWID`); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

const putProject = "INSERT OR IGNORE INTO projects VALUES(?,?,?,?)"
const putNote = "INSERT OR REPLACE INTO n VALUES(?,?,?,?,?,?)"

// 一个检出目录：主仓，或 git worktree
type tree struct {
	path, repo, branch string
	t                  int64 // HEAD 的修改时间，也就是上次切换分支或提交
}

// 会话用过、现在还在的目录 → 它所在的检出目录
type checkouts struct {
	trees []*tree          // 现存的
	of    map[string]*tree // cwd →
}

// 直接读 .git/worktrees，比逐仓跑 git 快得多
func findTrees(x *index) *checkouts {
	cwds := slices.Collect(maps.Keys(x.cwds()))
	roots, repos := make([]string, len(cwds)), make([]string, len(cwds))
	parallel(len(cwds), func(i int) {
		if exists(cwds[i]) {
			if roots[i], repos[i] = checkout(cwds[i]); repos[i] != "" {
				if real, err := filepath.EvalSymlinks(repos[i]); err == nil { // 同一个仓有两个名字时只认一个
					repos[i] = real
				}
			}
		}
	})
	all := slices.DeleteFunc(slices.Compact(slices.Sorted(slices.Values(repos))), func(r string) bool { return r == "" })
	found := make([][]*tree, len(all))
	parallel(len(all), func(i int) {
		read := func(path, meta string) {
			head, err1 := os.ReadFile(meta + "/HEAD")
			st, err2 := os.Stat(meta + "/HEAD")
			if err1 == nil && err2 == nil && exists(path) { // 否则是登记残缺，或目录已删
				branch := strings.TrimPrefix(strings.TrimSpace(string(head)), "ref: refs/heads/") // 游离状态时是提交号
				found[i] = append(found[i], &tree{path, all[i], branch, st.ModTime().UnixMilli()})
			}
		}
		read(all[i], all[i]+"/.git")
		metas, _ := os.ReadDir(all[i] + "/.git/worktrees")
		for _, m := range metas {
			meta := all[i] + "/.git/worktrees/" + m.Name()
			if gitdir, err := os.ReadFile(meta + "/gitdir"); err == nil {
				read(filepath.Dir(strings.TrimSpace(string(gitdir))), meta)
			}
		}
	})
	c := &checkouts{trees: slices.Concat(found...), of: map[string]*tree{}}
	byPath := map[string]*tree{}
	for _, t := range c.trees {
		byPath[t.path] = t
	}
	for i, d := range cwds {
		t := byPath[roots[i]]
		if t == nil && repos[i] != "" { // 目录名经过了软链接
			real, _ := filepath.EvalSymlinks(roots[i])
			t = byPath[real]
		}
		if t != nil {
			c.of[d] = t
		}
	}
	return c
}

// 判断一个目录和 dir 是不是同一个项目：同一主仓的检出目录（包括已删的工作树），不在仓库里时是 dir 和它下面。
// 家目录和根目录不算项目，返回 nil。第一屏就要用，所以只读 .git，不等 findTrees
func projectAt(dir string) func(cwd string) bool {
	repo := mainRepo(dir)
	roots := []string{first(repo, dir)}
	if real, err := filepath.EvalSymlinks(roots[0]); err == nil && real != roots[0] {
		roots = append(roots, real)
	}
	if slices.Contains(roots, home) || slices.Contains(roots, "/") {
		return nil
	}
	if repo != "" {
		for _, r := range slices.Clone(roots) {
			roots = append(roots, filepath.Dir(r)+"/.rex-worktrees/"+filepath.Base(r))
		}
		metas, _ := os.ReadDir(repo + "/.git/worktrees")
		for _, m := range metas {
			if b, err := os.ReadFile(repo + "/.git/worktrees/" + m.Name() + "/gitdir"); err == nil {
				roots = append(roots, filepath.Dir(strings.TrimSpace(string(b))))
			}
		}
	}
	return func(cwd string) bool {
		if m := orcaTree.FindStringSubmatch(cwd); m != nil && repo != "" && m[1] == filepath.Base(repo) {
			return true
		}
		return slices.ContainsFunc(roots, func(r string) bool { return cwd == r || strings.HasPrefix(cwd, r+"/") })
	}
}

// 记下每个工作树的分支，通常什么都没变，那就什么都不写
// 记下现存的工作树在哪个分支，删掉以后才能重建
func (c *checkouts) note() error {
	if !slices.ContainsFunc(c.trees, func(t *tree) bool { return t.path != t.repo }) {
		return nil
	}
	notes, err := openNotes()
	if err != nil {
		return err
	}
	defer notes.Close()
	rows, err := notes.Query("SELECT id, repo||char(10)||branch FROM n WHERE id LIKE 'tree:%'")
	if err != nil {
		return err
	}
	defer rows.Close()
	noted := map[string]string{}
	for rows.Next() {
		var id, v string
		if err := rows.Scan(&id, &v); err != nil {
			return err
		}
		noted[id] = v
	}
	for _, t := range c.trees {
		if t.path != t.repo && noted["tree:"+t.path] != t.repo+"\n"+t.branch {
			if _, err := notes.Exec(putNote, "tree:"+t.path, t.path, t.repo, t.branch, t.branch, time.Now().UnixMilli()); err != nil {
				return err
			}
		}
	}
	return rows.Err()
}

// 没有会话的工作树也要能搜到：当成一个没有正文的会话，临时加进索引
func (x *index) withIdle(c *checkouts) *index {
	used := map[*tree]bool{}
	for _, t := range c.of {
		used[t] = true
	}
	var out bytes.Buffer
	b := newBuilder(&out)
	for _, t := range c.trees {
		if !used[t] && t.path != t.repo {
			b.add(&session{file: "tree:" + t.path, id: t.path, agent: "shell", cwd: t.path, branch: t.branch, title: "（无会话）" + t.branch, t: t.t}, 0, false, nil)
		}
	}
	if b.sessions() == 0 || b.finish() != nil {
		return x
	}
	s, _ := parseSegment("", out.Bytes())
	return &index{x.manifest, x.dir, append(slices.Clone(x.segs), s)}
}
