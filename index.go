package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
	_ "modernc.org/sqlite"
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
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && isJSONL(p) {
			out = append(out, [2]string{agent, p})
		}
		return nil // 读不了的目录跳过
	})
	return
}

// 本机所有会话文件：{agent, 路径}
func localFiles() (out [][2]string) {
	// claude 第三层起是子 agent 的记录，只取前两层
	for _, a := range []string{"claude", "pi"} {
		dirs, _ := os.ReadDir(local[a])
		for _, d := range dirs {
			files, _ := os.ReadDir(filepath.Join(local[a], d.Name()))
			for _, f := range files {
				if isJSONL(f.Name()) {
					out = append(out, [2]string{a, filepath.Join(local[a], d.Name(), f.Name())})
				}
			}
		}
	}
	out = append(out, walk("codex", local["codex"])...)
	dirs, _ := os.ReadDir(agyDir + "/brain")
	for _, d := range dirs {
		out = append(out, [2]string{"agy", agyDir + "/brain/" + d.Name() + "/.system_generated/logs/transcript.jsonl"})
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

const schema = 5 // 改了解析、分词或表结构就加一，旧索引会自动重建

func open(file string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil { // 索引含对话正文
		return nil, err
	}
	return sql.Open("sqlite", (&url.URL{Scheme: "file", Path: file, RawQuery: "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_txlock=immediate"}).String())
}

func openIndex() (*sql.DB, error) {
	db, err := open(home + "/.cache/resume/index.db")
	if err != nil {
		return nil, err
	}
	var v int
	if err := db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		return nil, fmt.Errorf("打不开索引：%w。在沙箱里运行时，要允许写 ~/.cache/resume 和 ~/.local/share/resume", err)
	}
	if v != schema {
		if _, err := db.Exec(fmt.Sprintf("DROP TABLE IF EXISTS s; DROP TABLE IF EXISTS f; PRAGMA user_version=%d", schema)); err != nil {
			return nil, err
		}
	}
	// f 的 rowid = s.rowid * 10000 + 段号
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS s(file TEXT PRIMARY KEY, stamp TEXT, id TEXT, agent TEXT, cwd TEXT, branch TEXT, title TEXT, t INTEGER, hidden INTEGER, yolo INTEGER, head TEXT, prompts TEXT, replies TEXT);
		CREATE INDEX IF NOT EXISTS s_t ON s(t);
		CREATE VIRTUAL TABLE IF NOT EXISTS f USING fts5(title, mine, reply, content='', contentless_delete=1);
		CREATE VIRTUAL TABLE IF NOT EXISTS v USING fts5vocab(f, row)`) // v：每个词出现在多少段里
	return db, err
}

type job struct {
	agent, file, stamp string
	s                  *parsed
	cwd, title         string
	hidden             bool
	head               string // 分过词的标题、目录、分支
	chunks             []chunk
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
	j.head = tokenize(j.title + " " + place(j.cwd) + " " + s.branch)
	j.chunks = chunks(s)
	for i := range j.chunks {
		j.chunks[i].text = tokenize(j.chunks[i].text)
	}
}

func first(list ...string) string {
	for _, s := range list {
		if s != "" {
			return s
		}
	}
	return ""
}

func (j *job) save(tx *sql.Tx) error {
	if err := drop(tx, j.file); err != nil {
		return err
	}
	s := j.s
	res, err := tx.Exec("INSERT INTO s VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)", j.file, j.stamp, s.id, j.agent, j.cwd, s.branch, j.title, s.t, j.hidden, s.yolo,
		strings.Join([]string{j.title, j.cwd, s.branch, s.id, j.agent}, "\n"), strings.Join(s.prompts, "\n\n"), strings.Join(s.replies, "\n\n"))
	if err != nil || len(j.chunks) == 0 {
		return err
	}
	row, _ := res.LastInsertId()
	put, err := tx.Prepare("INSERT INTO f(rowid, title, mine, reply) VALUES(?,?,?,?)")
	if err != nil {
		return err
	}
	defer put.Close()
	for n, c := range j.chunks {
		mine, reply := c.text, ""
		if !c.mine {
			mine, reply = "", c.text
		}
		if _, err := put.Exec(row*10000+int64(n), j.head, mine, reply); err != nil {
			return err
		}
	}
	return nil
}

func drop(tx *sql.Tx, file string) error {
	var row int64
	switch err := tx.QueryRow("SELECT rowid FROM s WHERE file=?", file).Scan(&row); err {
	case nil:
	case sql.ErrNoRows:
		return nil
	default:
		return err
	}
	if _, err := tx.Exec("DELETE FROM f WHERE rowid BETWEEN ? AND ?", row*10000, row*10000+maxChunks); err != nil {
		return err
	}
	_, err := tx.Exec("DELETE FROM s WHERE file=?", file)
	return err
}

// 让索引跟上磁盘：只重读改过的文件，删掉已不存在的
func refresh(db *sql.DB) error {
	known := map[string]string{}
	rows, err := db.Query("SELECT file, stamp FROM s WHERE agent<>'shell'")
	if err != nil {
		return err
	}
	for rows.Next() {
		var f, stamp string
		if err := rows.Scan(&f, &stamp); err != nil {
			return err
		}
		known[f] = stamp
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var todo []*job
	seen := map[string]bool{}
	check := func(files [][2]string) {
		for _, f := range files {
			st, err := os.Stat(f[1])
			if err != nil {
				continue
			}
			seen[f[1]] = true
			if stamp := fmt.Sprintf("%d:%d", st.ModTime().UnixNano(), st.Size()); known[f[1]] != stamp {
				todo = append(todo, &job{agent: f[0], file: f[1], stamp: stamp})
			}
		}
	}
	check(localFiles())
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
	defer func() { tx.Rollback() }()
	for _, f := range gone {
		if err := drop(tx, f); err != nil {
			return err
		}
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
			} else if err := j.save(tx); err != nil {
				return err
			}
			*j = job{} // 正文已入库，尽早释放
			if n++; n%100 == 0 {
				if loud {
					fmt.Fprintf(os.Stderr, "\r建立索引 %d/%d…", n, len(todo))
				}
				if err := tx.Commit(); err != nil {
					return err
				}
				if tx, err = db.Begin(); err != nil {
					return err
				}
			}
		}
		if loud {
			fmt.Fprint(os.Stderr, "\r\x1b[K")
		}
	}
	if rescan {
		if _, err := tx.Exec("INSERT OR REPLACE INTO s VALUES(?,?,'','','','','',0,1,0,'','','')", manifest, mstamp); err != nil {
			return err
		}
	}
	return tx.Commit()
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

// 没有会话的现存工作树也要能找到。直接读 .git/worktrees，比逐仓跑 git 快得多
func refreshTrees(db *sql.DB) error {
	cwds, err := liveDirs(db)
	if err != nil {
		return err
	}
	repos := map[string]bool{}
	for _, d := range cwds {
		if r := mainRepo(d); r != "" {
			repos[r] = true
		}
	}
	notes, err := openNotes()
	if err != nil {
		return err
	}
	defer notes.Close()
	ntx, err := notes.Begin()
	if err != nil {
		return err
	}
	defer ntx.Rollback()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM s WHERE agent='shell'"); err != nil {
		return err
	}
	for repo := range repos {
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
			if _, err := ntx.Exec(putNote, "tree:"+tree, tree, repo, branch, branch, time.Now().UnixMilli()); err != nil {
				return err
			}
			for _, c := range cwds {
				if c == tree || strings.HasPrefix(c, tree+"/") {
					continue next
				}
			}
			if _, err := tx.Exec("INSERT OR REPLACE INTO s VALUES(?,'',?,'shell',?,?,?,?,0,0,?,'','')", "tree:"+tree, tree, tree, branch, "（无会话）"+branch,
				st.ModTime().UnixMilli(), tree+"\n"+branch+"\nshell"); err != nil {
				return err
			}
		}
	}
	if err := ntx.Commit(); err != nil {
		return err
	}
	return tx.Commit()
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
