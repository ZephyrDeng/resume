package main

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

var le = binary.LittleEndian

// 目录的修改时间没变，里面的文件名就没变：记住名字，下次只看每个文件的时间，省掉一大半
type names struct {
	at   int64
	list []string
}

var dirs struct {
	sync.Mutex
	old, now map[string]names
	changed  bool
}

func loadDirs() {
	dirs.old, dirs.now = map[string]names{}, map[string]names{}
	b, _ := os.ReadFile(cacheDir() + "dirs")
	next := func() string {
		part, rest, _ := bytes.Cut(b, []byte{0})
		b = rest
		return text(part)
	}
	for len(b) > 0 {
		dir := next()
		at, _ := strconv.ParseInt(next(), 10, 64)
		n, _ := strconv.Atoi(next())
		if n < 0 || n > len(b) { // 文件坏了
			return
		}
		list := make([]string, n)
		for i := range list {
			list[i] = next()
		}
		dirs.old[dir] = names{at, list}
	}
}

func saveDirs() {
	if !dirs.changed && len(dirs.now) == len(dirs.old) {
		return
	}
	var out bytes.Buffer
	for dir, d := range dirs.now {
		fmt.Fprintf(&out, "%s\x00%d\x00%d\x00", dir, d.at, len(d.list))
		for _, n := range d.list {
			out.WriteString(n)
			out.WriteByte(0)
		}
	}
	tmp := fmt.Sprintf("%sdirs.%d", cacheDir(), os.Getpid())
	if os.WriteFile(tmp, out.Bytes(), 0o600) == nil { // 写不了就下次再列一遍
		os.Rename(tmp, cacheDir()+"dirs")
	}
}

func namesIn(dir string) []string {
	var at unix.Stat_t
	if unix.Stat(dir, &at) != nil {
		return nil
	}
	now := at.Mtim.Nano()
	known, ok := dirs.old[dir]
	if !ok || known.at != now {
		f, err := os.Open(dir)
		if err != nil {
			return nil
		}
		defer f.Close()
		known, ok = names{at: now}, false
		known.list, _ = f.Readdirnames(-1)
	}
	// 刚改过的不记：有的文件系统时间只精确到几毫秒，紧接着又加了文件会看不出来
	if dirs.now != nil && time.Now().UnixNano()-now > 2e9 {
		dirs.Lock()
		dirs.now[dir] = known
		dirs.changed = dirs.changed || !ok
		dirs.Unlock()
	}
	return known.list
}

func readDir(dir string) []entry {
	list := namesIn(dir)
	from, prefix := unix.AT_FDCWD, dir+"/"
	if len(list) > 50 { // 文件多时先打开目录，省得每个文件都把整条路径走一遍
		if f, err := os.Open(dir); err == nil {
			defer f.Close()
			from, prefix = int(f.Fd()), ""
		}
	}
	out := make([]entry, len(list))
	parallel(len(list), func(i int) {
		var st unix.Stat_t
		if unix.Fstatat(from, prefix+list[i], &st, 0) == nil {
			out[i] = entry{list[i], st.Mode&unix.S_IFMT == unix.S_IFDIR, st.Mtim.Nano(), st.Size}
		}
	})
	return slices.DeleteFunc(out, func(e entry) bool { return e.name == "" }) // 断掉的软链接
}

// 把 n 件事分给四分之三的核同时做，再多反而互相等
func parallel(n int, do func(i int)) {
	var wg sync.WaitGroup
	workers := min(n, max(1, runtime.NumCPU()*3/4))
	for w := range workers {
		wg.Go(func() {
			for i := w; i < n; i += workers {
				do(i)
			}
		})
	}
	wg.Wait()
}

var archive = strings.TrimRight(os.Getenv("RESUME_ARCHIVE"), "/") // 可选：移走的老会话所在目录

func inArchive(file string) bool { return archive != "" && strings.HasPrefix(file, archive+"/") }

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func first(list ...string) string {
	for _, s := range list {
		if s != "" {
			return s
		}
	}
	return ""
}

func envOr(key, fallback string) string { return first(os.Getenv(key), fallback) }

func agentOf(name string) *agent {
	for _, a := range agents {
		if a.name == name {
			return a
		}
	}
	return nil
}

func listAll() []unit {
	loadDirs()
	defer saveDirs()
	lists := make([][]unit, len(agents))
	var wg sync.WaitGroup
	for i, a := range agents {
		wg.Go(func() { lists[i] = a.list() })
	}
	wg.Wait()
	return slices.Concat(lists...)
}

// 归档里按原样放着 codex/、pi/ 两个子目录
func listArchive() (out []unit) {
	var walk func(agent, dir string)
	walk = func(agent, dir string) {
		for _, e := range readDir(dir) {
			if e.dir {
				walk(agent, dir+"/"+e.name)
			} else if isJSONL(e.name) {
				out = append(out, unit{agent, dir + "/" + e.name, stampOf(e.mtime, e.size)})
			}
		}
	}
	walk("pi", archive+"/pi")
	walk("codex", archive+"/codex")
	return
}

func (x *index) byFile() map[string]slot {
	n := 0
	for _, s := range x.segs {
		n += s.sessions
	}
	out := make(map[string]slot, n)
	for _, s := range x.segs {
		for i := range s.sessions {
			if !s.dead[i] {
				out[text(s.field(i, fFile))] = slot{s, i}
			}
		}
	}
	return out
}

// 会话用过的目录
func (x *index) cwds() map[string]bool {
	out := map[string]bool{}
	for _, s := range x.segs {
		for i := range s.sessions {
			if !s.dead[i] && !s.is(i, isHidden) && len(s.field(i, fCwd)) > 0 {
				out[text(s.field(i, fCwd))] = true
			}
		}
	}
	return out
}

// 磁盘和索引差在哪：要重读的、已不存在的。数据库本身也占一条，它没变就不用打开
func (x *index) diff(known map[string]slot, units []unit, archived bool) (todo []unit, gone []slot) {
	seen := map[*segment][]bool{}
	for _, s := range x.segs {
		seen[s] = slices.Clone(s.dead)
	}
	same := func(u unit) bool {
		k, ok := known[u.file]
		if ok {
			seen[k.seg][k.i] = true
		}
		return ok && k.seg.stamp(k.i) == u.stamp
	}
	unchanged := make([]bool, len(units))
	parallel(len(units), func(i int) { unchanged[i] = same(units[i]) })
	intact := map[string]bool{} // 没变或暂时读不了的数据库，里面的会话都留着
	for i, u := range units {
		if isStore(u) {
			intact[u.file] = unchanged[i]
			if !unchanged[i] {
				inside, err := agentOf(u.agent).expand(u.file)
				if err != nil {
					fmt.Fprintf(os.Stderr, "这次没读成 %s：%v\n", u.file, err)
					intact[u.file] = true
					continue
				}
				for _, in := range inside {
					if !same(in) {
						todo = append(todo, in)
					}
				}
			}
		}
		if !unchanged[i] {
			todo = append(todo, u)
		}
	}
	for _, s := range x.segs {
		for i, ok := range seen[s] {
			if ok {
				continue
			}
			file := text(s.field(i, fFile))
			if at := strings.LastIndexByte(file, '#'); at > 0 && intact[file[:at]] || inArchive(file) && !archived {
				continue
			}
			gone = append(gone, slot{s, i})
		}
	}
	return
}

type job struct {
	unit
	data []byte // 只含这一个会话的一块索引
	err  error
}

// 解析、切段、分词都在这里并行做完，写的时候只剩合并
func (j *job) prepare(info map[string]side) {
	p := &parsed{hidden: true}
	if !isStore(j.unit) {
		if p, j.err = agentOf(j.agent).parse(j.file); j.err != nil {
			return
		}
	}
	x := info[p.id]
	s := &session{file: j.file, id: p.id, agent: j.agent, cwd: first(p.cwd, x.cwd), branch: p.branch, t: p.t, yolo: p.yolo}
	s.title = first(p.named, x.title, p.title)
	if s.title == "" && len(p.prompts) > 0 {
		s.title = p.prompts[0]
	}
	s.title = cut(oneLine(s.title), 120)
	// 没有真人输入的空会话也记一条并隐藏，避免每次重新解析
	hidden := p.hidden || x.hidden || len(p.prompts) == 0 || p.id == ""
	var cs []chunk
	if !hidden {
		s.calls = p.calls.String()
		s.prompts, s.replies, s.turns, cs = strings.Join(p.prompts, "\n\n"), strings.Join(p.replies, "\n\n"), p.turns(), chunks(p)
	}
	var out bytes.Buffer
	b := newBuilder(&out)
	b.add(s, j.stamp, hidden, cs)
	j.err = b.finish()
	j.data = out.Bytes()
}

// 让索引跟上磁盘：只重读改过的文件。step 不为空时分几批写，每写一批就报告一次进度和当时的索引
func (x *index) refresh(step func(x *index, done, total int)) (*index, error) {
	known := make(chan map[string]slot, 1)
	go func() { known <- x.byFile() }()
	units := listAll()
	stamp, archived := x.Archive, false // 归档文件不再变化，清单变了才重扫；移动硬盘没插时保留旧索引
	if st, err := os.Stat(archive + "/MANIFEST.tsv"); archive != "" && err == nil {
		if stamp = st.ModTime().UnixNano(); stamp != x.Archive {
			archived, units = true, append(units, listArchive()...)
		}
	}
	todo, gone := x.diff(<-known, units, archived)
	if len(todo)+len(gone) == 0 && !archived {
		return x, nil
	}
	unlock, err := waitFileLock(cacheDir() + "lock")
	if err != nil {
		if len(x.segs) == 0 {
			return x, fmt.Errorf("写不了索引：%w。在沙箱里运行时，要允许写 ~/.cache/resume 和 ~/.local/share/resume", err)
		}
		return x, nil // 只能读的环境里，用上次的索引照样能搜
	}
	defer unlock()
	now, err := openIndex()
	if err != nil {
		return x, err
	}
	if !slices.EqualFunc(now.segs, x.segs, func(a, b *segment) bool { return a.name == b.name && slices.Equal(a.dead, b.dead) }) {
		x = now // 等锁的时候别的进程更新过
		todo, gone = x.diff(x.byFile(), units, archived)
	}
	var info map[string]side
	if slices.ContainsFunc(todo, func(u unit) bool { return u.agent == "codex" || u.agent == "agy" }) {
		info = sideInfo()
	}
	batch := len(todo)
	if step != nil && batch > 400 { // 新的先进索引，马上就能搜到
		times := map[string]int64{}
		for _, u := range todo {
			if st, err := os.Stat(u.file); err == nil {
				times[u.file] = st.ModTime().UnixNano()
			}
		}
		slices.SortStableFunc(todo, func(a, b unit) int { return cmp.Compare(times[b.file], times[a.file]) })
		batch = 200
	}
	total := len(todo)
	for done := 0; ; batch *= 2 {
		some := todo[:min(batch, len(todo))]
		todo = todo[len(some):]
		at := x.Archive
		if len(todo) == 0 { // 归档要等全部写完才算扫过
			at = stamp
		}
		old := x.byFile()
		next, err := x.commit(at, func(b *builder) ([]slot, error) {
			ready := make(chan *job, runtime.NumCPU())
			go func() {
				parallel(len(some), func(i int) {
					j := &job{unit: some[i]}
					j.prepare(info)
					ready <- j
				})
				close(ready)
			}()
			n := 0
			for j := range ready { // 做完一个并一个，正文不会都堆在内存里
				if n++; step != nil && n%50 == 0 {
					step(nil, done+n, total)
				}
				if j.err != nil { // 旧的那份留着，下次再试
					fmt.Fprintf(os.Stderr, "跳过读不了的会话 %s：%v\n", j.file, j.err)
					continue
				}
				s, err := parseSegment("", j.data)
				if err != nil {
					return nil, err
				}
				if b.merge(s); len(old) > 0 {
					if k, ok := old[j.file]; ok {
						gone = append(gone, k)
					}
				}
			}
			return gone, b.err
		})
		if err != nil {
			return x, err
		}
		x, gone, done = next, nil, done+len(some)
		if len(todo) == 0 {
			return x, nil
		}
		step(x, done, total)
	}
}

// 一个数据库里有很多会话
func isStore(u unit) bool { return agentOf(u.agent).expand != nil && strings.HasSuffix(u.file, ".db") }
