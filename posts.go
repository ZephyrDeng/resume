package main

import (
	"bufio"
	"bytes"
	"cmp"
	"database/sql"
	"encoding/binary"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
)

// 倒排索引：每个词在哪些段落出现、有多重，连续存放，搜索时顺着读一遍就能打分。
// SQLite 自带的全文索引给每个命中的段落都要另查一次表，长问句要几百毫秒，所以没有用它。
//
// 大部分会话在一个整块文件里，直接映射进内存。之后新增或改过的会话各是一小块，放在 post 表，攒多了再合成新的整块。
// post 表：row=0 存整块的文件名；其余 row 是会话行号，seg 为空表示这个会话在整块里的内容已作废。

const maxPending = 200 // 零散的小块每次搜索都要读一遍，超过这个数就合并

// 段落的种类。标题一栏含完整路径、id，只用来找字面命中，不打分
const (
	head = iota
	mine
	reply
)

var le = binary.LittleEndian

// 一块索引依次是：
//
//	会话数、段落数、词数、词表长度（各 4 字节）
//	每个会话的行号、时间（各 8 字节）
//	每个段落属于第几个会话；词数<<2 | 种类（各 4 字节）
//	每个词在词表里的起点；它的列表的起点（各 4 字节，末尾多一个终点）
//	词表：按字典序，每个词前后都有一个换行
//	列表：（和上一个段落号的差，权重）…，变长整数
type segment struct {
	sessions, docs, terms                              int
	rows, owner, size, wordAt, listAt, wordList, lists []byte
}

func u32(b []byte, i int) int { return int(le.Uint32(b[4*i:])) }

func parseSegment(b []byte) *segment {
	s := &segment{sessions: u32(b, 0), docs: u32(b, 1), terms: u32(b, 2)}
	words, rest := u32(b, 3), b[16:]
	next := func(n int) []byte {
		part := rest[:n]
		rest = rest[n:]
		return part
	}
	s.rows, s.owner, s.size = next(16*s.sessions), next(4*s.docs), next(4*s.docs)
	s.wordAt, s.listAt, s.wordList, s.lists = next(4*s.terms+4), next(4*s.terms+4), next(words), rest
	return s
}

func (s *segment) row(i int) int64  { return int64(le.Uint64(s.rows[16*i:])) }
func (s *segment) time(i int) int64 { return int64(le.Uint64(s.rows[16*i+8:])) }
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

// 哪些会话可能含有 t：1<<种类 表示在哪里出现。parts 是 t 切成的几截，要都在同一段或紧邻的下一段里
func (s *segment) having(t string, parts []string) []uint8 {
	at := make([]uint64, s.docs) // 每段有哪几截，只看前 64 截
	for n, w := range parts {
		pattern := w
		if n > 0 || !strings.HasPrefix(t, w) { // 前面还有别的字，那它一定是一个词的开头
			pattern = "\n" + pattern
		}
		if n < len(parts)-1 || !strings.HasSuffix(t, w) { // 后面还有别的字，那它一定是结尾
			pattern += "\n"
		}
		for pos, term := 0, 0; ; term++ {
			i := bytes.Index(s.wordList[pos:], []byte(pattern))
			if i < 0 {
				break
			}
			term += sort.Search(s.terms-term, func(n int) bool { return u32(s.wordAt, term+n+1) > pos+i })
			if s.word(term)[0] != folded[0] {
				s.each(term, func(doc, _ int) { at[doc] |= 1 << n })
			}
			pos = u32(s.wordAt, term+1)
		}
	}
	kinds, all := make([]uint8, s.sessions), uint64(1)<<len(parts)-1
	for d, got := range at {
		owner, kind := u32(s.owner, d), s.size[4*d]&3
		if d+1 < s.docs && u32(s.owner, d+1) == owner && s.size[4*d+4]&3 == kind {
			got |= at[d+1]
		}
		if got == all {
			kinds[owner] |= 1 << kind
		}
	}
	return kinds
}

type postings struct {
	last int
	data []byte
}

func (l *postings) add(doc, weight int) {
	l.data = binary.AppendUvarint(binary.AppendUvarint(l.data, uint64(doc-l.last)), uint64(weight))
	l.last = doc
}

const folded = "\x01" // 去掉重音的写法，存的时候加这个前缀

type builder struct {
	rows, owner, size []byte
	lists             map[string]*postings
}

func newBuilder() *builder { return &builder{lists: map[string]*postings{}} }

func (b *builder) list(word string) *postings {
	l := b.lists[word]
	if l == nil {
		l = &postings{}
		b.lists[strings.Clone(word)] = l
	}
	return l
}

// 权重是标题 2、你说的话 1.5、回复 1，存成两倍的整数。行号入库时才知道，先空着
func (b *builder) session(t int64, all, title string, chunks []chunk) {
	owner := len(b.rows) / 16
	b.rows = le.AppendUint64(le.AppendUint64(b.rows, 0), uint64(t))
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
	passage(head, all, 0, nil, 0)
	titled, words := map[string]int{}, 0 // 每一段都带上标题的词，标题和正文各中一个词也能找到
	for w := range tokens(strings.ToLower(title)) {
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
func (b *builder) merge(s *segment, dead map[int64]bool) {
	owners := make([]int, s.sessions) // 旧编号 → 新编号，-1 表示作废
	for i := range owners {
		if owners[i] = -1; !dead[s.row(i)] {
			owners[i] = len(b.rows) / 16
			b.rows = append(b.rows, s.rows[16*i:16*i+16]...)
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
				l = b.list(string(s.word(t)))
			}
			l.add(docs[doc], weight)
		})
	}
}

func (b *builder) write(to io.Writer) error {
	words := slices.Sorted(maps.Keys(b.lists))
	var wordAt, listAt, wordList []byte
	size := 0
	for _, w := range words {
		wordAt, listAt = le.AppendUint32(wordAt, uint32(len(wordList))), le.AppendUint32(listAt, uint32(size))
		wordList = append(append(wordList, '\n'), w...)
		size += len(b.lists[w].data)
	}
	if size > math.MaxUint32 {
		return fmt.Errorf("索引超过 4 GB，放不下了")
	}
	wordAt, listAt = le.AppendUint32(wordAt, uint32(len(wordList))), le.AppendUint32(listAt, uint32(size))
	wordList = append(wordList, '\n')
	var top []byte
	for _, n := range []int{len(b.rows) / 16, len(b.owner) / 4, len(words), len(wordList)} {
		top = le.AppendUint32(top, uint32(n))
	}
	for _, part := range [][]byte{top, b.rows, b.owner, b.size, wordAt, listAt, wordList} {
		if _, err := to.Write(part); err != nil {
			return err
		}
	}
	for _, w := range words {
		if _, err := to.Write(b.lists[w].data); err != nil {
			return err
		}
	}
	return nil
}

type posts struct {
	segs []*segment
	dead map[int64]bool
}

func cacheDir() string { return home + "/.cache/resume/" }

// 一条语句读完，看到的就是同一时刻的整块和小块
func openPosts(db interface {
	Query(string, ...any) (*sql.Rows, error)
}) (*posts, error) {
	rows, err := db.Query("SELECT row, seg FROM post")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	x := &posts{dead: map[int64]bool{}}
	for rows.Next() {
		var row int64
		var seg []byte
		if err := rows.Scan(&row, &seg); err != nil {
			return nil, err
		}
		if seg == nil {
			x.dead[row] = true
			continue
		}
		if row == 0 {
			if seg, err = mapFile(cacheDir() + string(seg)); err != nil {
				return nil, err
			}
		}
		x.segs = append(x.segs, parseSegment(seg))
	}
	return x, rows.Err()
}

// 进程很快就退出，不必解除映射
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

// 把 b 和已有的索引合成一个新的整块。tx 握着写锁，所以同一时刻只有一个进程在合并
func compact(tx *sql.Tx, b *builder) error {
	x, err := openPosts(tx)
	if err != nil {
		return err
	}
	for _, s := range x.segs {
		b.merge(s, x.dead)
	}
	var old string
	if err := tx.QueryRow("SELECT seg FROM post WHERE row=0").Scan(&old); err != nil && err != sql.ErrNoRows {
		return err
	}
	name := fmt.Sprintf("posts-%d", time.Now().UnixNano())
	// 用过的整块留到下次合并再删，正要打开它的进程不会扑空
	files, _ := filepath.Glob(cacheDir() + "posts-*")
	for _, f := range files {
		if filepath.Base(f) != old {
			os.Remove(f)
		}
	}
	f, err := os.OpenFile(cacheDir()+name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	out := bufio.NewWriterSize(f, 1<<20)
	if err := b.write(out); err != nil {
		return err
	}
	if err := out.Flush(); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM post"); err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO post VALUES(0, ?)", name)
	return err
}

// 允许只命中部分词，按最相关的那一段打分（BM25），越罕见的词分量越重
func (x *posts) relevant(q string, limit int) []hit {
	words := slices.Collect(tokens(unaccent(strings.ToLower(q))))
	if len(words) == 0 {
		return nil
	}
	total, length := 0, 0
	weights, scores := make([][]int, len(x.segs)), make([][]float64, len(x.segs))
	for i, s := range x.segs {
		weights[i], scores[i] = make([]int, s.docs), make([]float64, s.docs)
		for d := range s.docs {
			if n := u32(s.size, d); n&3 != head {
				total++
				length += n >> 2
			}
		}
	}
	average := float64(length) / float64(total)
	for i, w := range words {
		prefix := i == len(words)-1 && asciiEnd.MatchString(w) // 最后一个词可能还没打完
		in := 0
		for i, s := range x.segs {
			sum := weights[i]
			for _, w := range []string{w, folded + w} {
				for t, end := s.find(w, prefix); t < end; t++ {
					s.each(t, func(doc, weight int) {
						if sum[doc] == 0 && weight > 0 {
							in++
						}
						sum[doc] += weight
					})
				}
			}
		}
		rare := math.Log((float64(total-in) + .5) / (float64(in) + .5))
		for i, s := range x.segs {
			for d, n := range weights[i] {
				if n == 0 {
					continue
				}
				weights[i][d] = 0
				if f := float64(n) / 2; rare > 0 { // 一半以上的段落都有的词（a、the）说明不了什么
					scores[i][d] += rare * f * 2.2 / (f + 1.2*(.25+.75*float64(u32(s.size, d)>>2)/average))
				}
			}
		}
	}
	type scored struct {
		row, t int64
		best   float64
	}
	var all []scored
	for i, s := range x.segs {
		best := make([]float64, s.sessions)
		for d, v := range scores[i] {
			if v > 0 {
				o := u32(s.owner, d)
				best[o] = max(best[o], v)
			}
		}
		for o, v := range best {
			if v > 0 && !x.dead[s.row(o)] {
				all = append(all, scored{s.row(o), s.time(o), v})
			}
		}
	}
	slices.SortFunc(all, func(a, b scored) int {
		if a.best != b.best {
			return cmp.Compare(b.best, a.best)
		}
		return cmp.Or(cmp.Compare(b.t, a.t), cmp.Compare(a.row, b.row)) // 同样的话说过好几次，最近的在前
	})
	var out []hit
	for _, s := range all[:min(len(all), limit)] {
		out = append(out, hit{row: s.row})
	}
	return out
}

// 每个词都字面出现过的会话。check 表示还要核对原文：带标点的词、三个字以上的中文，切开后每一截都在附近，但不一定连着
func (x *posts) literal(terms []string) (found []hit) {
	slices.SortStableFunc(terms, func(a, b string) int { return len(b) - len(a) }) // 长词少见，先查它
	for _, s := range x.segs {
		tiers, check, left := make([]uint8, s.sessions), false, s.sessions
		for n, t := range terms {
			if n > 0 && (left < 300 || len(t) == 1) { // 剩得不多了，或只差一个字母：几乎每个词都含 a，直接看原文更快
				check = true
				break
			}
			low := strings.ToLower(t) // t 只转过 ASCII 字母，索引里的词全是小写
			parts := slices.Collect(tokens(low))
			check, left = check || len(parts) != 1 || parts[0] != t, 0
			for i, at := range s.having(low, parts) { // 标题里有是 0 档，你说过是 1，只在回复里是 2
				if tiers[i] = max(tiers[i], [8]uint8{nowhere, 0, 1, 0, 2, 0, 1, 0}[at]); tiers[i] < nowhere {
					left++
				}
			}
		}
		for i, tier := range tiers {
			if tier < nowhere && !x.dead[s.row(i)] {
				found = append(found, hit{s.row(i), int(tier), s.time(i), check})
			}
		}
	}
	return
}
