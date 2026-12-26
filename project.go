package main

import (
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

// 同一主机的 SSH、SCP 和 HTTPS 地址共用一把键，忽略登录信息、查询参数和片段。
func originKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "file://") {
		raw = pathOf(raw)
	}
	if filepath.IsAbs(raw) {
		return "file://" + filepath.Clean(raw)
	}
	if !strings.Contains(raw, "://") {
		host, path, ok := strings.Cut(raw, ":")
		if !ok || strings.Contains(host, "/") {
			return ""
		}
		raw = "ssh://" + host + "/" + path
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	switch u.Scheme {
	case "https", "http", "ssh", "git":
	default:
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if port := u.Port(); port != "" && !(u.Scheme == "ssh" && port == "22" || u.Scheme == "https" && port == "443" || u.Scheme == "http" && port == "80") {
		host += ":" + port
	}
	path := strings.TrimSuffix(strings.Trim(u.EscapedPath(), "/"), ".git")
	if path == "" {
		return ""
	}
	return host + "/" + path
}

type gitProject struct{ common, origin string }

// 从最近的 .git 解析工作树指针，支持相对路径和裸仓库的 linked worktree。
func commonDir(cwd string) string {
	if !filepath.IsAbs(cwd) {
		return ""
	}
	dir, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return ""
	}
	root, isDir := gitRoot(dir)
	if root == "" {
		return ""
	}
	path := root + "/.git"
	if isDir {
		return path
	}
	b, err := os.ReadFile(path)
	ptr, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
	if err != nil || !ok || ptr == "" {
		return ""
	}
	if !filepath.IsAbs(ptr) {
		ptr = filepath.Join(root, ptr)
	}
	if b, err = os.ReadFile(ptr + "/commondir"); err == nil {
		base := strings.TrimSpace(string(b))
		if filepath.IsAbs(base) {
			return base
		}
		return filepath.Join(ptr, base)
	}
	return ptr
}

// Git 写出的常见格式直接读取。引号、转义和多 URL 交给 git config。
var simpleOrigin = regexp.MustCompile(`(?m)^\[remote "origin"\]\r?\n[ \t]+url = ([^\s"#;\\]+)\r?$`)

func identify(dir string) gitProject {
	var st syscall.Stat_t
	if dir == "" || syscall.Stat(dir, &st) != nil || !exists(dir+"/HEAD") {
		return gitProject{}
	}
	p := gitProject{common: fmt.Sprintf("%d:%d", st.Dev, st.Ino)}
	config := dir + "/config"
	b, err := os.ReadFile(config)
	if err != nil {
		return p
	}
	if m := simpleOrigin.FindSubmatch(b); m != nil && strings.Count(strings.ToLower(string(b)), "url") == 1 {
		p.origin = originKey(string(m[1]))
	} else if strings.Contains(strings.ToLower(string(b)), "origin") {
		raw, _, err := git(dir, "config", "--file", config, "--no-includes", "--get-all", "remote.origin.url")
		if err == nil && !strings.Contains(raw, "\n") {
			p.origin = originKey(raw)
		}
	}
	return p
}

type membership struct{ agent, id, cwd, origin string }

// 每批只查一次同一个仓库。会话追加、归档或重建缓存时，保留首次确认的归属。
func rememberProjects(records []membership) error {
	roots := map[string]string{}
	repos := map[string]gitProject{}
	for _, r := range records {
		if _, ok := roots[r.cwd]; ok {
			continue
		}
		repo := commonDir(r.cwd)
		roots[r.cwd] = repo
		if repo != "" {
			repos[repo] = gitProject{}
		}
	}
	if len(records) == 0 {
		return nil
	}
	dirs := slices.Collect(maps.Keys(repos))
	keys := make([]gitProject, len(dirs))
	parallel(len(dirs), func(i int) { keys[i] = identify(dirs[i]) })
	for i, dir := range dirs {
		repos[dir] = keys[i]
	}
	db, err := openNotes()
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(putProject)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, r := range records {
		p := repos[roots[r.cwd]]
		if r.origin != "" && r.origin != p.origin {
			p = gitProject{origin: r.origin}
		}
		// 空记录也保留，防止重建索引后旧会话被新仓库认领。
		if _, err = stmt.Exec(r.agent, r.id, p.common, p.origin); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type sessionKey struct{ agent, id string }

func (o *jsonOptions) scope(q *query) error {
	dir, err := filepath.Abs(o.project)
	if err != nil {
		return err
	}
	target := identify(commonDir(dir))
	if target.common == "" {
		return fmt.Errorf("不是 Git 工作区：%s", dir)
	}
	db, err := openNotes()
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.Query("SELECT agent,id,common FROM projects WHERE common=?1 OR (origin<>'' AND origin=?2)", target.common, target.origin)
	if err != nil {
		return err
	}
	defer rows.Close()
	o.evidence = map[sessionKey]string{}
	for rows.Next() {
		var key sessionKey
		var common string
		if err = rows.Scan(&key.agent, &key.id, &common); err != nil {
			return err
		}
		evidence := "origin"
		if common == target.common {
			evidence = "git_common_dir"
		}
		o.evidence[key] = evidence
	}
	q.rules = append(q.rules, func(s *segment, i int) bool {
		return o.evidence[sessionKey{text(s.field(i, fAgent)), text(s.field(i, fID))}] != ""
	})
	return rows.Err()
}
