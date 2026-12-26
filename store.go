package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// 索引存在 ~/.cache/resume/：几个只写一次的块文件（seg-*），和一份清单 index.json，说明现在用哪几块、
// 块里哪些会话已作废。块直接映射进内存，搜索时没有解码和拷贝。
//
// 改过的会话写进新的一块，旧块里的那份记为作废；相邻的块差不多大时就合并，所以块的个数始终很少。
// 清单靠改名原子替换，读的人不用加锁；写的人用 lock 文件排队。

const schema = 10 // 改了解析、分词或文件格式就加一，旧索引会自动重建

func cacheDir() string { return home + "/.cache/resume/" }

type manifest struct {
	Schema  int
	Archive int64 // 归档清单的修改时间，变了才重扫归档
	Segs    []struct {
		Name string
		Dead []int // 作废的会话，块内编号
	}
}

// 一块依次是（数字都是小端）：
//
//	正文：每个会话「你说的话、agent 的回复、发言顺序、工具调用」
//	每个会话：时间、stamp、标志（各 8 字节）
//	每个会话 6 个短字段在「短字段」里的起点（各 4 字节，末尾多一个终点）；4 段正文的起点（各 8 字节，同样多一个）
//	每个段落：属于第几个会话；词数<<2 | 种类（各 4 字节）
//	每个词：在词表里的起点、它的列表的起点（各 4 字节，末尾多一个终点）；出现在几个段落里（4 字节）
//	短字段
//	词表：按字典序，每个词前后都有一个换行
//	列表：（和上一个段落号的差，权重）…，变长整数
//	结尾：8 个长度和版本号。最后才写，没写完的文件一眼就能认出来
type segment struct {
	name                                          string
	sessions, docs, terms                         int
	body, recs, metaAt, bodyAt, owner, size       []byte
	wordAt, listAt, inDocs, meta, wordList, lists []byte
	dead                                          []bool
}

const footer = 9 * 8

const ( // 标志
	isHidden = 1 << iota // 没有真人输入、子 agent 等：不显示，只为了不重复解析
	isYolo
	isSubagent
)

// 段落的种类。标题一栏含完整路径、id，只用来找字面命中，不打分
const (
	head = iota
	mine
	reply
)

func u32(b []byte, i int) int { return int(le.Uint32(b[4*i:])) }
func u64(b []byte, i int) int { return int(le.Uint64(b[8*i:])) }

func text(b []byte) string { return unsafe.String(unsafe.SliceData(b), len(b)) } // 映射从不解除，可以一直引用

func bytesOf(s string) []byte { return unsafe.Slice(unsafe.StringData(s), len(s)) } // 只读

func parseSegment(name string, b []byte) (*segment, error) {
	bad := fmt.Errorf("索引文件 %s 不完整", name)
	if len(b) < footer {
		return nil, bad
	}
	foot, rest := b[len(b)-footer:], b[:len(b)-footer]
	if u64(foot, 8) != schema {
		return nil, bad
	}
	s := &segment{name: name, sessions: u64(foot, 1), docs: u64(foot, 2), terms: u64(foot, 3)}
	for _, part := range []struct {
		to *[]byte
		n  int
	}{{&s.body, u64(foot, 0)}, {&s.recs, 24 * s.sessions}, {&s.metaAt, 24*s.sessions + 4}, {&s.bodyAt, 32*s.sessions + 8},
		{&s.owner, 4 * s.docs}, {&s.size, 4 * s.docs}, {&s.wordAt, 4*s.terms + 4}, {&s.listAt, 4*s.terms + 4}, {&s.inDocs, 4 * s.terms},
		{&s.meta, u64(foot, 4)}, {&s.wordList, u64(foot, 5)}, {&s.lists, u64(foot, 6)}} {
		if part.n < 0 || part.n > len(rest) {
			return nil, bad
		}
		*part.to, rest = rest[:part.n], rest[part.n:]
	}
	if len(rest) != 0 {
		return nil, bad
	}
	s.dead = make([]bool, s.sessions)
	return s, nil
}

func (s *segment) time(i int) int64    { return int64(u64(s.recs, 3*i)) }
func (s *segment) stamp(i int) uint64  { return uint64(u64(s.recs, 3*i+1)) }
func (s *segment) is(i, flag int) bool { return u64(s.recs, 3*i+2)&flag != 0 }

const ( // 短字段
	fFile = iota
	fID
	fAgent
	fCwd
	fBranch
	fTitle
)

func (s *segment) field(i, f int) []byte { return s.meta[u32(s.metaAt, 6*i+f):u32(s.metaAt, 6*i+f+1)] }

const ( // 正文
	bPrompts = iota
	bReplies
	bTurns
	bTools
)

func (s *segment) bodyOf(i, f int) []byte { return s.body[u64(s.bodyAt, 4*i+f):u64(s.bodyAt, 4*i+f+1)] }

func (s *segment) session(i int) *session {
	f := func(n int) string { return text(s.field(i, n)) }
	return &session{file: f(fFile), id: f(fID), agent: f(fAgent), cwd: f(fCwd), branch: f(fBranch), title: f(fTitle), t: s.time(i), yolo: s.is(i, isYolo), subagent: s.is(i, isSubagent),
		prompts: text(s.bodyOf(i, bPrompts)), replies: text(s.bodyOf(i, bReplies)), turns: s.bodyOf(i, bTurns), calls: text(s.bodyOf(i, bTools))}
}

func (s *segment) word(term int) []byte {
	return s.wordList[u32(s.wordAt, term)+1 : u32(s.wordAt, term+1)]
}

func (s *segment) each(term int, use func(doc, weight int)) {
	list, doc := s.lists[u32(s.listAt, term):u32(s.listAt, term+1)], 0
	for i := 0; i < len(list); {
		step, weight := int(list[i]), 0
		if i++; step >= 0x80 {
			v, n := binary.Uvarint(list[i-1:])
			step, i = int(v), i-1+n
		}
		if weight = int(list[i]); weight >= 0x80 {
			v, n := binary.Uvarint(list[i:])
			weight, i = int(v), i+n-1
		}
		i++
		doc += step
		use(doc, weight)
	}
}

// 等于 w 的词；prefix 时是以 w 开头的词
func (s *segment) find(w string, prefix bool) (from, to int) {
	from = sort.Search(s.terms, func(i int) bool { return string(s.word(i)) >= w })
	for to = from; to < s.terms && bytes.HasPrefix(s.word(to), []byte(w)) && (prefix || len(s.word(to)) == len(w)); to++ {
	}
	return
}

type postings struct {
	last, docs int
	data       []byte
}

func (l *postings) add(doc, weight int) {
	l.data = binary.AppendUvarint(binary.AppendUvarint(l.data, uint64(doc-l.last)), uint64(weight))
	l.last = doc
	if weight > 0 {
		l.docs++
	}
}

const folded = "\x01" // 去掉重音的写法，存的时候加这个前缀

// 正在写的一块。正文边收边写进 out，其余攒在内存里
type builder struct {
	out                        io.Writer
	err                        error
	wrote                      uint64
	recs, metaAt, bodyAt, meta []byte
	owner, size                []byte
	lists                      map[string]*postings
}

func newBuilder(out io.Writer) *builder { return &builder{out: out, lists: map[string]*postings{}} }

func (b *builder) sessions() int { return len(b.recs) / 24 }

func (b *builder) list(word string) *postings {
	l := b.lists[word]
	if l == nil {
		l = &postings{}
		b.lists[strings.Clone(word)] = l
	}
	return l
}

func (b *builder) record(t int64, stamp uint64, flags int, fields [6][]byte, bodies [4][]byte) {
	b.recs = le.AppendUint64(le.AppendUint64(le.AppendUint64(b.recs, uint64(t)), stamp), uint64(flags))
	for _, f := range fields {
		b.metaAt = le.AppendUint32(b.metaAt, uint32(len(b.meta)))
		b.meta = append(b.meta, f...)
	}
	for _, p := range bodies {
		b.bodyAt = le.AppendUint64(b.bodyAt, b.wrote)
		b.wrote += uint64(len(p))
		if b.err == nil {
			_, b.err = b.out.Write(p)
		}
	}
}

// 权重是标题 2、你说的话 1.5、回复 1，存成两倍的整数
func (b *builder) add(s *session, stamp uint64, hidden bool, chunks []chunk) {
	owner, flags := b.sessions(), 0
	if s.subagent {
		flags |= isSubagent
	}
	if s.yolo {
		flags |= isYolo
	}
	if hidden {
		flags |= isHidden
	}
	b.record(s.t, stamp, flags, [6][]byte{[]byte(s.file), []byte(s.id), []byte(s.agent), []byte(s.cwd), []byte(s.branch), []byte(s.title)},
		[4][]byte{[]byte(s.prompts), []byte(s.replies), s.turns, []byte(s.calls)})
	if hidden {
		return
	}
	found := map[string]int{}
	passage := func(kind int, text string, weight int, same map[string]int, words int) {
		clear(found)
		maps.Copy(found, same)
		for w := range tokens(strings.ToLower(text)) {
			if u := unaccent(w); u != w { // 打分时 é 和 e 一样；字面匹配只认原样，所以去掉重音的另存一份
				found[w] += 0
				w = folded + u
			}
			found[w] += weight
			words++
		}
		doc := len(b.owner) / 4
		for w, sum := range found {
			b.list(w).add(doc, sum)
		}
		b.owner, b.size = le.AppendUint32(b.owner, uint32(owner)), le.AppendUint32(b.size, uint32(words<<2|kind))
	}
	passage(head, strings.Join([]string{s.title, s.cwd, s.branch, s.id, s.agent}, " "), 0, nil, 0)
	titled, words := map[string]int{}, 0 // 每一段都带上标题的词，标题和正文各中一个词也能找到
	for w := range tokens(strings.ToLower(s.title + " " + place(s.cwd) + " " + s.branch)) {
		if u := unaccent(w); u != w {
			w = folded + u
		}
		titled[w] += 4
		words++
	}
	for _, c := range chunks {
		if c.mine {
			passage(mine, c.text, 3, titled, words)
		} else {
			passage(reply, c.text, 2, titled, words)
		}
	}
}

// 并入另一块，跳过已作废的会话
func (b *builder) merge(s *segment) {
	owners := make([]int, s.sessions) // 旧编号 → 新编号，-1 表示作废
	for i := range owners {
		if owners[i] = -1; !s.dead[i] {
			owners[i] = b.sessions()
			b.record(s.time(i), s.stamp(i), u64(s.recs, 3*i+2), [6][]byte{s.field(i, 0), s.field(i, 1), s.field(i, 2), s.field(i, 3), s.field(i, 4), s.field(i, 5)},
				[4][]byte{s.bodyOf(i, 0), s.bodyOf(i, 1), s.bodyOf(i, 2), s.bodyOf(i, bTools)})
		}
	}
	docs := make([]int, s.docs)
	for i := range docs {
		if docs[i] = -1; owners[u32(s.owner, i)] >= 0 {
			docs[i] = len(b.owner) / 4
			b.owner = le.AppendUint32(b.owner, uint32(owners[u32(s.owner, i)]))
			b.size = append(b.size, s.size[4*i:4*i+4]...)
		}
	}
	for t := range s.terms {
		var l *postings
		s.each(t, func(doc, weight int) {
			if docs[doc] < 0 {
				return
			}
			if l == nil {
				l = b.list(text(s.word(t)))
			}
			l.add(docs[doc], weight)
		})
	}
}

func (b *builder) finish() error {
	words := slices.Sorted(maps.Keys(b.lists))
	var wordAt, listAt, inDocs, wordList []byte
	size := 0
	for _, w := range words {
		l := b.lists[w]
		wordAt, listAt, inDocs = le.AppendUint32(wordAt, uint32(len(wordList))), le.AppendUint32(listAt, uint32(size)), le.AppendUint32(inDocs, uint32(l.docs))
		wordList = append(append(wordList, '\n'), w...)
		size += len(l.data)
	}
	if max(size, len(b.meta), len(wordList)) > math.MaxUint32 {
		return errors.New("索引超过 4 GB，放不下了")
	}
	wordAt, listAt = le.AppendUint32(wordAt, uint32(len(wordList))), le.AppendUint32(listAt, uint32(size))
	wordList = append(wordList, '\n')
	b.metaAt, b.bodyAt = le.AppendUint32(b.metaAt, uint32(len(b.meta))), le.AppendUint64(b.bodyAt, b.wrote)
	put := func(p []byte) {
		if b.err == nil {
			_, b.err = b.out.Write(p)
		}
	}
	for _, part := range [][]byte{b.recs, b.metaAt, b.bodyAt, b.owner, b.size, wordAt, listAt, inDocs, b.meta, wordList} {
		put(part)
	}
	for _, w := range words {
		put(b.lists[w].data)
	}
	var foot []byte
	for _, n := range []int{int(b.wrote), b.sessions(), len(b.owner) / 4, len(words), len(b.meta), len(wordList), size, 0, schema} {
		foot = le.AppendUint64(foot, uint64(n))
	}
	put(foot)
	return b.err
}

// 某一时刻的完整索引。打开后不再变；更新会得到新的一份
type index struct {
	manifest
	dir  string
	segs []*segment
}

func openIndex() (*index, error) { return openIndexAt(cacheDir()) }

func openIndexAt(dir string) (*index, error) {
	for try := 0; ; try++ {
		x := &index{dir: dir, manifest: manifest{Schema: schema}}
		b, err := os.ReadFile(dir + "index.json")
		if errors.Is(err, fs.ErrNotExist) {
			return x, nil
		}
		if err != nil {
			return nil, err
		}
		var m manifest
		if json.Unmarshal(b, &m) != nil || m.Schema != schema {
			return x, nil
		}
		x.manifest = m
		for _, g := range m.Segs {
			var s *segment
			if b, err = mapFile(dir + g.Name); err == nil {
				if s, err = parseSegment(g.Name, b); err == nil {
					for _, i := range g.Dead {
						s.dead[i] = true
					}
				}
			}
			if err != nil {
				break
			}
			x.segs = append(x.segs, s)
		}
		if err == nil {
			return x, nil
		}
		if try == 3 { // 读清单和打开块之间，别的进程可能刚好合并过；一直这样就是文件坏了或被清理工具删了
			return &index{dir: dir, manifest: manifest{Schema: schema}}, nil
		}
		time.Sleep(time.Duration(try) * 5 * time.Millisecond)
	}
}

func mapFile(name string) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	return syscall.Mmap(int(f.Fd()), 0, int(st.Size()), syscall.PROT_READ, syscall.MAP_SHARED)
}

func waitFileLock(path string) (unlock func(), err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// 索引里的一个会话
type slot struct {
	seg *segment
	i   int
}

// 写入新会话、作废旧的，返回新索引。add 往新块里写，并返回要作废的。调用时要握着锁，而且 x 是最新的
func (x *index) commit(archive int64, add func(*builder) ([]slot, error)) (*index, error) {
	name := fmt.Sprintf("seg-%d", time.Now().UnixNano())
	f, err := os.OpenFile(x.dir+name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := bufio.NewWriterSize(f, 1<<20)
	b := newBuilder(out)
	if dead, err := add(b); err != nil {
		os.Remove(x.dir + name)
		return nil, err
	} else {
		segs := slices.Clone(x.segs)
		for i, s := range segs { // 别的 goroutine 可能还在搜 x，所以不改它的
			next := *s
			next.dead = slices.Clone(s.dead)
			for _, p := range dead {
				if p.seg == s {
					next.dead[p.i] = true
				}
			}
			segs[i] = &next
		}
		// 从最新的块往回看：不比新块大多少的，或大半已作废的，都并进来
		size, keep := int(b.wrote)+len(b.meta), len(segs)
		for i := len(segs) - 1; i >= 0; i-- {
			s, gone := segs[i], 0
			for _, d := range s.dead {
				if d {
					gone++
				}
			}
			if whole := len(s.body) + len(s.meta); whole > 2*size && gone*2 < s.sessions {
				break
			} else {
				size, keep = size+whole, i
			}
		}
		for _, s := range segs[keep:] {
			b.merge(s)
		}
		next := &index{dir: x.dir, manifest: manifest{Schema: schema, Archive: archive}, segs: segs[:keep:keep]}
		if err = errors.Join(b.finish(), out.Flush()); err == nil {
			var whole []byte
			if whole, err = mapFile(x.dir + name); err == nil {
				var s *segment
				if s, err = parseSegment(name, whole); err == nil {
					if s.sessions > 0 {
						next.segs = append(next.segs, s)
					}
					if err = next.save(); err == nil {
						return next, nil
					}
				}
			}
		}
	}
	os.Remove(x.dir + name)
	return nil, err
}

func (x *index) save() error {
	x.Segs = nil
	used := map[string]bool{}
	for _, s := range x.segs {
		var dead []int
		for i, d := range s.dead {
			if d {
				dead = append(dead, i)
			}
		}
		x.Segs = append(x.Segs, struct {
			Name string
			Dead []int
		}{s.name, dead})
		used[s.name] = true
	}
	b, err := json.Marshal(x.manifest)
	if err != nil {
		return err
	}
	tmp := x.dir + "index.json.new"
	if err := errors.Join(os.WriteFile(tmp, b, 0o600), os.Rename(tmp, x.dir+"index.json")); err != nil {
		return err
	}
	// 清掉不再用的块，和 0.3 及更早版本留下的文件。正要打开它们的进程会发现文件没了，重读清单即可
	for _, p := range []string{"seg-*", "posts-*", "index.db*"} {
		files, _ := filepath.Glob(x.dir + p)
		for _, f := range files {
			if !used[filepath.Base(f)] {
				os.Remove(f)
			}
		}
	}
	return nil
}
