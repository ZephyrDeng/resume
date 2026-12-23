package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
	"modernc.org/sqlite"
)

var (
	home    = os.Getenv("HOME")
	agyDir  = home + "/.gemini/antigravity-cli"
	archive = strings.TrimRight(os.Getenv("RESUME_ARCHIVE"), "/") // 可选：移走的老会话所在目录
	local   = map[string]string{"claude": home + "/.claude/projects", "pi": home + "/.pi/agent/sessions", "codex": home + "/.codex/sessions"}
)

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func inArchive(file string) bool { return archive != "" && strings.HasPrefix(file, archive+"/") }

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func isJSONL(f string) bool {
	return (strings.HasSuffix(f, ".jsonl") || strings.HasSuffix(f, ".jsonl.zst")) && !strings.HasPrefix(filepath.Base(f), "._")
}

func walk(agent, root string) (out [][2]string) {
	filepath.WalkDir(root+"/", func(p string, d fs.DirEntry, err error) error { // 结尾的 / 让它也能走进软链接
		if err == nil && !d.IsDir() && isJSONL(p) {
			out = append(out, [2]string{agent, p})
		}
		return nil // 读不了的目录跳过
	})
	return
}

func names(dir string) []string {
	f, err := os.Open(dir)
	if err != nil {
		return nil
	}
	defer f.Close()
	list, _ := f.Readdirnames(-1)
	return list
}

// 本机所有会话文件：{agent, 路径}
func localFiles() (out [][2]string) {
	// claude 第三层起是子 agent 的记录，只取前两层
	for _, a := range []string{"claude", "pi"} {
		for _, d := range names(local[a]) {
			dir := local[a] + "/" + d + "/"
			for _, f := range names(dir) {
				if isJSONL(f) {
					out = append(out, [2]string{a, dir + f})
				}
			}
		}
	}
	out = append(out, walk("codex", local["codex"])...)
	for _, d := range names(agyDir + "/brain") {
		out = append(out, [2]string{"agy", agyDir + "/brain/" + d + "/.system_generated/logs/transcript.jsonl"})
	}
	return
}

type side struct {
	cwd, title string
	hidden     bool
}

// agy 与 codex 的标题、agy 的目录存在各自的旁路文件里
func sideInfo() map[string]side {
	info := map[string]side{}
	each := func(file string, use func(r map[string]any)) {
		b, _ := os.ReadFile(file)
		for line := range bytes.Lines(b) {
			var r map[string]any
			if json.Unmarshal(line, &r) == nil {
				use(r)
			}
		}
	}
	str := func(v any) string { s, _ := v.(string); return s }
	each(home+"/.codex/session_index.jsonl", func(r map[string]any) { info[str(r["id"])] = side{title: str(r["thread_name"])} })
	each(agyDir+"/history.jsonl", func(r map[string]any) {
		if id := str(r["conversationId"]); id != "" {
			info[id] = side{cwd: str(r["workspace"])}
		}
	})

	// immutable：agy 没在跑时 WAL 文件不存在，普通只读方式打不开。没装 agy 或库正被重写时，退回 history.jsonl
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: agyDir + "/conversation_summaries.db", RawQuery: "immutable=1&mode=ro"}).String())
	if err != nil {
		return info
	}
	defer db.Close()
	rows, err := db.Query("SELECT conversation_id, coalesce(title,''), coalesce(workspace_uris,''), coalesce(nesting_depth,0) FROM conversation_summaries")
	if err != nil {
		return info
	}
	defer rows.Close()
	for rows.Next() {
		var id, title, uris string
		var depth int
		if rows.Scan(&id, &title, &uris, &depth) != nil {
			continue
		}
		cwd := info[id].cwd
		var list []string
		if json.Unmarshal([]byte(uris), &list); cwd == "" && len(list) > 0 {
			if u, err := url.Parse(list[0]); err == nil {
				cwd = u.Path
			}
		}
		info[id] = side{cwd, title, depth > 0}
	}
	return info
}

const schema = 6 // 改了解析、分词或表结构就加一，旧索引会自动重建

func open(file string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil { // 索引含对话正文
		return nil, err
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: file, RawQuery: "_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_txlock=immediate"}).String())
	if err != nil {
		return nil, err
	}
	db.SetMaxIdleConns(runtime.NumCPU()) // 默认只留 2 个，几个线程同时查时会反复开关数据库
	for range 500 {                      // 几个进程同时把新库切到 WAL 时，SQLite 会立刻报忙，不等 busy_timeout
		var busy *sqlite.Error
		if err = db.Ping(); !errors.As(err, &busy) || busy.Code()&0xff != 5 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		return nil, fmt.Errorf("打不开 %s：%w。在沙箱里运行时，要允许写 ~/.cache/resume 和 ~/.local/share/resume", file, err)
	}
	return db, nil
}

func openIndex() (*sql.DB, error) {
	db, err := open(cacheDir() + "index.db")
	if err != nil {
		return nil, err
	}
	ready := func(q interface {
		QueryRow(string, ...any) *sql.Row
	}) (bool, error) {
		var v int
		var posts string
		if err := q.QueryRow("PRAGMA user_version").Scan(&v); err != nil || v != schema {
			return false, err
		}
		if err := q.QueryRow("SELECT seg FROM post WHERE row=0").Scan(&posts); err != nil {
			return err == sql.ErrNoRows, nil
		}
		return exists(cacheDir() + posts), nil // 清缓存的工具可能只删了其中一个文件
	}
	if ok, err := ready(db); err != nil || ok {
		return db, err
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if ok, err := ready(tx); err != nil || ok { // 等锁的时候别的进程已经建好了
		return db, err
	}
	// 行号不能重复使用（AUTOINCREMENT）：倒排索引靠它认出作废的会话。正文单独一张表，扫会话列表时不用翻过它们
	if _, err := tx.Exec(fmt.Sprintf(`DROP TABLE IF EXISTS s; DROP TABLE IF EXISTS body; DROP TABLE IF EXISTS post; DROP TABLE IF EXISTS v; DROP TABLE IF EXISTS f;
		CREATE TABLE s(row INTEGER PRIMARY KEY AUTOINCREMENT, file TEXT UNIQUE, stamp TEXT, id TEXT, agent TEXT, cwd TEXT, branch TEXT, title TEXT, t INTEGER, hidden INTEGER, yolo INTEGER);
		CREATE INDEX s_t ON s(t);
		CREATE INDEX s_cwd ON s(agent, cwd);
		CREATE TABLE body(row INTEGER PRIMARY KEY, prompts TEXT, replies TEXT);
		CREATE TABLE post(row INTEGER PRIMARY KEY, seg BLOB);
		PRAGMA user_version=%d`, schema)); err != nil {
		return nil, err
	}
	return db, tx.Commit()
}

type job struct {
	agent, file, stamp string
	s                  *parsed
	cwd, title         string
	hidden             bool
	posts              []byte // 这个会话的倒排索引
	err                error
}

// 解析、切段、分词都在这里并行做完，写库只剩插入
func (j *job) prepare(info map[string]side) {
	if j.s, j.err = parse(j.agent, j.file); j.err != nil {
		return
	}
	s := j.s
	if j.agent == "agy" {
		s.id = strings.Split(strings.TrimPrefix(j.file, agyDir+"/brain/"), "/")[0]
	}
	x := info[s.id]
	j.cwd = first(s.cwd, x.cwd)
	j.title = first(s.named, x.title, s.title)
	if j.title == "" && len(s.prompts) > 0 {
		j.title = s.prompts[0]
	}
	j.title = cut(oneLine(j.title), 120)
	// 没有真人输入的空会话也写一行并隐藏，避免每次重新解析
	j.hidden = s.hidden || x.hidden || len(s.prompts) == 0 || s.id == ""
	if j.hidden {
		return
	}
	b := newBuilder()
	b.session(s.t, strings.Join([]string{j.title, j.cwd, s.branch, s.id, j.agent}, " "), j.title+" "+place(j.cwd)+" "+s.branch, chunks(s))
	var out bytes.Buffer
	b.write(&out)
	j.posts = out.Bytes()
}

func first(list ...string) string {
	for _, s := range list {
		if s != "" {
			return s
		}
	}
	return ""
}

const putSession = "INSERT OR REPLACE INTO s(file, stamp, id, agent, cwd, branch, title, t, hidden, yolo) VALUES(?,?,?,?,?,?,?,?,?,?)"

// whole 不为空时，倒排索引并进去，否则单独存一小块
func (j *job) save(tx *sql.Tx, whole *builder) error {
	if err := drop(tx, j.file); err != nil {
		return err
	}
	s := j.s
	res, err := tx.Exec(putSession, j.file, j.stamp, s.id, j.agent, j.cwd, s.branch, j.title, s.t, j.hidden, s.yolo)
	if err != nil || j.hidden {
		return err
	}
	row, _ := res.LastInsertId()
	le.PutUint64(j.posts[16:], uint64(row))
	if whole != nil {
		whole.merge(parseSegment(j.posts), nil)
	} else if _, err := tx.Exec("INSERT INTO post VALUES(?,?)", row, j.posts); err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO body VALUES(?,?,?)", row, strings.Join(s.prompts, "\n\n"), strings.Join(s.replies, "\n\n"))
	return err
}

func drop(tx *sql.Tx, file string) error {
	var row int64
	switch err := tx.QueryRow("SELECT row FROM s WHERE file=?", file).Scan(&row); err {
	case nil:
	case sql.ErrNoRows:
		return nil
	default:
		return err
	}
	for _, q := range []string{"DELETE FROM s WHERE row=?", "DELETE FROM body WHERE row=?"} {
		if _, err := tx.Exec(q, row); err != nil {
			return err
		}
	}
	res, err := tx.Exec("DELETE FROM post WHERE row=?", row)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 { // 在整块里，只能先记下作废
		_, err = tx.Exec("INSERT INTO post VALUES(?, NULL)", row)
	}
	return err
}

// 让索引跟上磁盘：只重读改过的文件，删掉已不存在的
func refresh(db *sql.DB) error {
	files := make(chan [][2]string, 1)
	go func() { files <- localFiles() }()
	known, err := pairs(db, "SELECT file, stamp FROM s WHERE agent<>'shell'")
	if err != nil {
		return err
	}
	var todo []*job
	seen := map[string]bool{}
	check := func(files [][2]string) {
		stamps := make([]string, len(files))
		parallel(len(files), func(i int) {
			if st, err := os.Stat(files[i][1]); err == nil {
				stamps[i] = fmt.Sprintf("%d:%d", st.ModTime().UnixNano(), st.Size())
			}
		})
		for i, f := range files {
			if stamps[i] == "" {
				continue
			}
			seen[f[1]] = true
			if known[f[1]] != stamps[i] {
				todo = append(todo, &job{agent: f[0], file: f[1], stamp: stamps[i]})
			}
		}
	}
	check(<-files)
	// 归档文件不再变化，清单变了才重扫；移动硬盘没插时保留旧索引
	manifest, mstamp := archive+"/MANIFEST.tsv", ""
	if st, err := os.Stat(manifest); err == nil {
		mstamp = strconv.FormatInt(st.ModTime().UnixNano(), 10)
	}
	rescan := mstamp != "" && known[manifest] != mstamp
	if rescan {
		check(walk("pi", archive+"/pi"))
		check(walk("codex", archive+"/codex"))
	}

	var gone []string
	for f := range known {
		if !seen[f] && (!inArchive(f) || (rescan && f != manifest)) {
			gone = append(gone, f)
		}
	}
	if len(todo)+len(gone) == 0 && !rescan {
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, f := range gone {
		if err := drop(tx, f); err != nil {
			return err
		}
	}
	todo = slices.DeleteFunc(todo, func(j *job) bool { // 等锁的时候，别的 resume 可能已经更新过
		var stamp string
		tx.QueryRow("SELECT stamp FROM s WHERE file=?", j.file).Scan(&stamp)
		return stamp == j.stamp
	})
	var pending int
	if err := tx.QueryRow("SELECT count(*) FROM post").Scan(&pending); err != nil {
		return err
	}
	var whole *builder // 改动攒多了，这次就合成新的整块
	if pending+len(todo) > maxPending {
		whole = newBuilder()
	}

	if len(todo) > 0 {
		info := sideInfo()
		in, out := make(chan *job), make(chan *job)
		var wg sync.WaitGroup
		for range max(1, runtime.NumCPU()/2) {
			wg.Go(func() {
				for j := range in {
					j.prepare(info)
					out <- j
				}
			})
		}
		go func() {
			for _, j := range todo {
				in <- j
			}
			close(in)
			wg.Wait()
			close(out)
		}()
		loud := len(todo) > 200 && term.IsTerminal(int(os.Stderr.Fd()))
		n := 0
		for j := range out {
			if j.err != nil {
				fmt.Fprintf(os.Stderr, "跳过读不了的文件 %s：%v\n", j.file, j.err)
			} else if err := j.save(tx, whole); err != nil {
				return err
			}
			*j = job{} // 正文已入库，尽早释放
			if n++; loud && n%100 == 0 {
				fmt.Fprintf(os.Stderr, "\r建立索引 %d/%d…", n, len(todo))
			}
		}
		if loud {
			fmt.Fprint(os.Stderr, "\r\x1b[K")
		}
	}
	if whole != nil {
		if err := compact(tx, whole); err != nil {
			return err
		}
	}
	if rescan {
		if _, err := tx.Exec(putSession, manifest, mstamp, "", "", "", "", "", 0, true, false); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// 把 n 件事分给一半的核同时做
func parallel(n int, do func(i int)) {
	var wg sync.WaitGroup
	workers := min(n, max(1, runtime.NumCPU()/2))
	for w := range workers {
		wg.Go(func() {
			for i := w; i < n; i += workers {
				do(i)
			}
		})
	}
	wg.Wait()
}

// 工作树删掉后要靠分支重建，pi 和 agy 又不记分支，所以另存一份。它无法从别处重建，不放在 .cache 里
func openNotes() (*sql.DB, error) {
	db, err := open(home + "/.local/share/resume/notes.db")
	if err == nil {
		_, err = db.Exec("CREATE TABLE IF NOT EXISTS n(id TEXT PRIMARY KEY, cwd TEXT, repo TEXT, branch TEXT, sha TEXT, t INTEGER)")
	}
	return db, err
}

const putNote = "INSERT OR REPLACE INTO n VALUES(?,?,?,?,?,?)"

// 没有会话的现存工作树也要能找到。直接读 .git/worktrees，比逐仓跑 git 快得多。通常什么都没变，那就什么都不写
func refreshTrees(db *sql.DB) error {
	cwds, err := liveDirs(db)
	if err != nil {
		return err
	}
	repos := make([]string, len(cwds))
	parallel(len(cwds), func(i int) { repos[i] = mainRepo(cwds[i]) })
	slices.Sort(repos)

	notes, err := openNotes()
	if err != nil {
		return err
	}
	defer notes.Close()
	noted, err := pairs(notes, "SELECT id, repo||char(10)||branch FROM n WHERE id LIKE 'tree:%'")
	if err != nil {
		return err
	}
	shown, err := pairs(db, "SELECT file, branch||char(10)||t FROM s WHERE agent='shell'")
	if err != nil {
		return err
	}
	idle := map[string]string{} // 没有会话的工作树 → 分支、时间
	for _, repo := range slices.Compact(repos) {
		if repo == "" {
			continue
		}
		metas, _ := os.ReadDir(repo + "/.git/worktrees")
	next:
		for _, m := range metas {
			meta := repo + "/.git/worktrees/" + m.Name()
			gitdir, err1 := os.ReadFile(meta + "/gitdir")
			head, err2 := os.ReadFile(meta + "/HEAD")
			st, err3 := os.Stat(meta + "/HEAD")
			tree := filepath.Dir(strings.TrimSpace(string(gitdir)))
			if err1 != nil || err2 != nil || err3 != nil || !exists(tree) { // 登记残缺，或目录已删
				continue
			}
			branch := strings.TrimPrefix(strings.TrimSpace(string(head)), "ref: refs/heads/") // 游离状态时是提交号
			if noted["tree:"+tree] != repo+"\n"+branch {
				if _, err := notes.Exec(putNote, "tree:"+tree, tree, repo, branch, branch, time.Now().UnixMilli()); err != nil {
					return err
				}
			}
			for _, c := range cwds {
				if c == tree || strings.HasPrefix(c, tree+"/") {
					continue next
				}
			}
			idle["tree:"+tree] = branch + "\n" + strconv.FormatInt(st.ModTime().UnixMilli(), 10)
		}
	}
	if maps.Equal(idle, shown) {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM s WHERE agent='shell'"); err != nil {
		return err
	}
	for file, v := range idle {
		tree := strings.TrimPrefix(file, "tree:")
		branch, t, _ := strings.Cut(v, "\n")
		if _, err := tx.Exec(putSession, file, "", tree, "shell", tree, branch, "（无会话）"+branch, t, false, false); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func pairs(db *sql.DB, query string) (map[string]string, error) {
	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// 会话用过、现在还在的目录
func liveDirs(db *sql.DB) (out []string, err error) {
	rows, err := db.Query("SELECT DISTINCT cwd FROM s WHERE cwd<>'' AND agent<>'shell'")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		if exists(d) {
			out = append(out, d)
		}
	}
	return out, rows.Err()
}
