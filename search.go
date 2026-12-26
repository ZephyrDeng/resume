package main

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"math"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"unicode"
)

type hit struct {
	slot
	tier  int
	other bool // 不属于当前项目
	t     int64
	score float32
	check bool
}

const nowhere = 3

// 每块里哪些会话可以出现在结果里
func (x *index) allowed(q query) [][]bool {
	out := make([][]bool, len(x.segs))
	for n, s := range x.segs {
		ok := make([]bool, s.sessions)
		for i := range ok {
			ok[i] = !s.dead[i] && !s.is(i, isHidden)
			for _, r := range q.rules {
				ok[i] = ok[i] && r(s, i)
			}
		}
		out[n] = ok
	}
	return out
}

// 留下最靠前的 n 个，按顺序排好。攒到几倍才整理一次，比全部排序快
type best struct {
	n    int
	list []hit
	full bool // 排过一次了，第 n 个就是门槛
	less func(a, b hit) int
}

func (b *best) add(h hit) {
	if b.full && b.less(h, b.list[b.n-1]) >= 0 { // 肯定进不了前 n
		return
	}
	if len(b.list) >= b.n && len(b.list) == cap(b.list) {
		b.trim()
	}
	b.list = append(b.list, h)
}

func (b *best) trim() []hit {
	slices.SortFunc(b.list, b.less)
	b.list = b.list[:min(len(b.list), b.n)]
	b.full = b.n > 0 && len(b.list) == b.n
	return b.list
}

func newBest(n int, less func(a, b hit) int) *best {
	return &best{n: n, list: make([]hit, 0, min(4*n, 4096)), less: less}
}

func newer(a, b hit) int { return cmp.Compare(b.t, a.t) }

// 当前项目的在前，然后按最近活动
func closer(a, b hit) int {
	if a.other != b.other {
		if b.other {
			return -1
		}
		return 1
	}
	return newer(a, b)
}

func (h *hit) outside(project func(string) bool) bool {
	return project != nil && !project(text(h.seg.field(h.i, fCwd)))
}

func recent(x *index, ok [][]bool, limit int, project func(string) bool) []hit {
	top := newBest(limit, closer)
	for n, s := range x.segs {
		for i, ok := range ok[n] {
			if ok {
				h := hit{slot: slot{s, i}, t: s.time(i)}
				h.other = h.outside(project)
				top.add(h)
			}
		}
	}
	return top.trim()
}

// 第一路：所有词都字面命中。标题、路径、分支命中的在前，然后是你说过的话、agent 的回复，同档先列当前项目，再按最近活动
func (x *index) exact(terms []string, ok [][]bool, limit int, project func(string) bool) []hit {
	order := func(a, b hit) int { return cmp.Or(cmp.Compare(a.tier, b.tier), closer(a, b)) }
	found := x.literal(terms, ok)
	for i := range found {
		found[i].other = found[i].outside(project)
	}
	slices.SortFunc(found, order)
	var sure []hit // 核对只会让一条往后排，所以按顺序核对，前 limit 条都定下来就停
	for size := limit; len(found) > 0 && (len(sure) < limit || order(sure[limit-1], found[0]) > 0); size *= 2 {
		some := found[:min(len(found), size)]
		found = found[len(some):]
		verify(some, terms)
		sure = append(sure, slices.DeleteFunc(some, func(h hit) bool { return h.tier == nowhere })...)
		slices.SortFunc(sure, order)
	}
	return sure[:min(len(sure), limit)]
}

// 对着原文核对：每个词都在标题路径里是 0，都在标题路径或你说的话里是 1，要算上回复是 2，有词没出现是 nowhere
func verify(hits []hit, terms []string) {
	var next atomic.Int32
	parallel(min(len(hits), runtime.NumCPU()), func(int) {
		var buf []byte
		for {
			n := int(next.Add(1)) - 1
			if n >= len(hits) {
				return
			}
			h := &hits[n]
			if !h.check {
				continue
			}
			left := slices.Clone(terms)
			buf = buf[:0]
			for _, f := range []int{fTitle, fCwd, fBranch, fID, fAgent} {
				buf = append(append(buf, h.seg.field(h.i, f)...), '\n')
			}
			h.tier = nowhere
			for tier, part := range [][]byte{buf, h.seg.bodyOf(h.i, bPrompts), h.seg.bodyOf(h.i, bReplies)} {
				left = slices.DeleteFunc(left, func(t string) bool { return containsFold(part, t) })
				if len(left) == 0 {
					h.tier = tier
					break
				}
			}
		}
	})
}

// t 是小写的；只认 ASCII 字母的大小写。先找 t 里最少见的一个字节，再比对前后
func containsFold(b []byte, t string) bool { return indexFold(b, t) >= 0 }

func indexFold(b []byte, t string) int {
	if strings.IndexFunc(t, func(c rune) bool { return 'a' <= c && c <= 'z' }) < 0 {
		return bytes.Index(b, []byte(t))
	}
	from, to := 0, len(t) // 字母少见的一段：没有大小写的字节最好找
	for i := 0; i < len(t); i++ {
		if t[i] < 'a' || t[i] > 'z' {
			from, to = i, i
			for to < len(t) && (t[to] < 'a' || t[to] > 'z') {
				to++
			}
			break
		}
	}
	same := func(at int) bool {
		if at < 0 || at+len(t) > len(b) {
			return false
		}
		for i := 0; i < len(t); i++ {
			if c := b[at+i]; c != t[i] && (c < 'A' || c > 'Z' || c+32 != t[i]) {
				return false
			}
		}
		return true
	}
	if from > 0 || to < len(t) {
		for pos := 0; ; pos++ {
			i := bytes.Index(b[pos:], []byte(t[from:to]))
			if i < 0 {
				return -1
			}
			if pos += i; same(pos - from) {
				return pos - from
			}
		}
	}
	rare := 0
	for i := range len(t) {
		if strings.IndexByte("etaoinsrhldcumfpgwybvkxjqz", t[i]) > strings.IndexByte("etaoinsrhldcumfpgwybvkxjqz", t[rare]) {
			rare = i
		}
	}
	low, up := -1, -1 // 这个字母的小写、大写下一次出现在哪
	next := func(c byte, pos int) int {
		if i := bytes.IndexByte(b[pos:], c); i >= 0 {
			return pos + i
		}
		return len(b)
	}
	for pos := 0; ; {
		if low < pos {
			low = next(t[rare], pos)
		}
		if up < pos {
			up = next(t[rare]-32, pos)
		}
		if pos = min(low, up); pos == len(b) {
			return -1
		}
		if same(pos - rare) {
			return pos - rare
		}
		pos++
	}
}

// 哪些会话可能含有 t：1<<种类 表示在哪里出现。parts 是 t 切成的几截，要都在同一段或紧邻的下一段里
func (s *segment) having(t string, parts []string) []uint8 {
	kinds := make([]uint8, s.sessions)
	if len(parts) == 0 || s.docs == 0 {
		if len(parts) == 0 { // 全是标点，索引里没有，只能看原文
			for i := range kinds {
				kinds[i] = 1<<mine | 1<<reply | 1<<head
			}
		}
		return kinds
	}
	scan := func(n int, use func(doc, weight int)) bool {
		pattern := parts[n]
		if n > 0 || !strings.HasPrefix(t, pattern) { // 前面还有别的字，那它一定是一个词的开头
			pattern = "\n" + pattern
		}
		if n < len(parts)-1 || !strings.HasSuffix(t, parts[n]) { // 后面还有别的字，那它一定是结尾
			pattern += "\n"
		}
		if pattern[0] == '\n' && pattern[len(pattern)-1] == '\n' { // 整个词，二分就能找到
			if from, to := s.find(parts[n], false); from < to {
				s.each(from, use)
			}
			return true
		}
		var terms []int
		size := 0
		for pos, term := 0, 0; ; term++ {
			i := bytes.Index(s.wordList[pos:], []byte(pattern))
			if i < 0 {
				break
			}
			term += sort.Search(s.terms-term, func(n int) bool { return u32(s.wordAt, term+n+1) > pos+i })
			if s.word(term)[0] != folded[0] {
				terms = append(terms, term)
				size += u32(s.listAt, term+1) - u32(s.listAt, term)
			}
			if len(terms) > 3000 || size > len(s.lists)/20 {
				return false
			}
			pos = u32(s.wordAt, term+1)
		}
		for _, t := range terms {
			s.each(t, use)
		}
		return true
	}
	if len(parts) == 1 {
		if !scan(0, func(doc, _ int) { kinds[u32(s.owner, doc)] |= 1 << (s.size[4*doc] & 3) }) { // 只打了一两个字母，到处都是
			return nil
		}
		return kinds
	}
	parts = parts[:min(len(parts), 64)]
	at, all := make([]uint64, s.docs), ^uint64(0)>>(64-len(parts)) // 每段有哪几截
	for n := range parts {
		if !scan(n, func(doc, _ int) { at[doc] |= 1 << n }) {
			return nil
		}
	}
	for d, got := range at {
		if got == 0 {
			continue
		}
		owner, kind := u32(s.owner, d), s.size[4*d]&3
		if got != all && d+1 < s.docs && u32(s.owner, d+1) == owner && s.size[4*d+4]&3 == kind {
			got |= at[d+1]
		}
		if got == all {
			kinds[owner] |= 1 << kind
		}
	}
	return kinds
}

// 每个词都字面出现过的会话。check 表示还要核对原文：带标点的词、三个字以上的中文，切开后每一截都在附近，但不一定连着
func (x *index) literal(terms []string, ok [][]bool) (found []hit) {
	terms = slices.Clone(terms)
	slices.SortStableFunc(terms, func(a, b string) int { return len(b) - len(a) }) // 长词少见，先查它
	for n, s := range x.segs {
		tiers, check, left := make([]uint8, s.sessions), false, s.sessions
		for k, t := range terms {
			if k > 0 && (left < 300 || len(t) == 1) { // 剩得不多了，或只差一个字母：几乎每个词都含 a，直接看原文更快
				check = true
				break
			}
			low := strings.ToLower(t) // t 只转过 ASCII 字母，索引里的词全是小写
			parts := slices.Collect(tokens(low))
			check, left = check || len(parts) != 1 || parts[0] != t, 0
			kinds := s.having(low, parts)
			if kinds == nil { // 太常见，查索引还不如从新到旧直接看原文，够数就停
				check, left = true, s.sessions
				for i := range tiers {
					if ok[n][i] && !slices.ContainsFunc([]int{fTitle, fCwd, fBranch, fID, fAgent}, func(f int) bool { return containsFold(s.field(i, f), t) }) {
						tiers[i] = max(tiers[i], 1)
					}
				}
				continue
			}
			for i, at := range kinds { // 标题里有是 0 档，你说过是 1，只在回复里是 2
				if tiers[i] = max(tiers[i], [8]uint8{nowhere, 0, 1, 0, 2, 0, 1, 0}[at]); tiers[i] < nowhere {
					left++
				}
			}
		}
		for i, tier := range tiers {
			if tier < nowhere && ok[n][i] {
				found = append(found, hit{slot: slot{s, i}, tier: int(tier), t: s.time(i), check: check})
			}
		}
	}
	return
}

var asciiEnd = regexp.MustCompile(`^\w{2,}$`)

// 第二路：允许只命中部分词，按最相关的那一段打分（BM25），越罕见的词分量越重
func (x *index) relevant(q string, ok [][]bool, limit int) []hit {
	return x.relevantWith(q, ok, limit, nil)
}
func (x *index) relevantWith(q string, ok [][]bool, limit int, hints *[]spelling) []hit {
	words := slices.Collect(tokens(unaccent(strings.ToLower(q))))
	if len(words) == 0 {
		return nil
	}
	total, length := 0, 0
	for _, s := range x.segs {
		for d := range s.docs {
			if n := u32(s.size, d); n&3 != head {
				total++
				length += n >> 2
			}
		}
	}
	average := float32(length) / float32(max(total, 1))
	norms := make([][]float32, len(x.segs)) // 段落越长，同样的次数越不算数
	for i, s := range x.segs {
		norms[i] = make([]float32, s.docs)
		for d := range norms[i] {
			norms[i][d] = 1.2 * (.25 + .75*float32(u32(s.size, d)>>2)/average)
		}
	}
	parts := make([][][]float32, min(4, len(words))) // 词分成几份同时算，最后加起来
	var alternatives [][]spelling
	if hints != nil {
		alternatives = make([][]spelling, len(parts))
	}
	parallel(len(parts), func(part int) {
		scores, weights := make([][]float32, len(x.segs)), make([][]uint16, len(x.segs))
		for i, s := range x.segs {
			scores[i] = make([]float32, s.docs)
		}
		parts[part] = scores
		add := func(lists [][]int, few, many int, worth float32) {
			rare := func(in int) float32 { return worth * float32(math.Log((float64(total-in)+.5)/(float64(in)+.5))) }
			if rare(few) <= 0 { // 一半以上的段落都有的词（a、the）说明不了什么
				return
			}
			if few == many { // 每块里只有一个词，不会重复计数，边读边加
				for i, s := range x.segs {
					for _, t := range lists[i] {
						s.score(t, rare(many), scores[i], norms[i])
					}
				}
				return
			}
			in, touched := 0, make([][]int32, len(x.segs))
			for i, s := range x.segs {
				if weights[i] == nil {
					weights[i] = make([]uint16, s.docs)
				}
				sum := weights[i]
				for _, t := range lists[i] {
					s.each(t, func(d, weight int) {
						if weight > 0 {
							if sum[d] == 0 {
								touched[i] = append(touched[i], int32(d))
							}
							sum[d] += uint16(min(weight, math.MaxUint16-int(sum[d])))
						}
					})
				}
				in += len(touched[i])
			}
			r := max(rare(in), 0)
			for i := range x.segs {
				for _, d := range touched[i] {
					f := float32(weights[i][d]) / 2
					scores[i][d] += r * f * 2.2 / (f + norms[i][d])
					weights[i][d] = 0
				}
			}
		}
		for i := part; i < len(words); i += len(parts) {
			w, last := words[i], i == len(words)-1
			lists, few, many := x.lists(w, last && asciiEnd.MatchString(w)) // 最后一个词可能还没打完
			add(lists, few, many, 1)
			if many <= 2 { // 几乎没人这么写，可能是拼错了：相近的词也算，但分量减半
				if near := x.similar(w, last, many); near != nil {
					few, many = x.count(near)
					add(near, few, many, .5)
					if hints != nil && few*2 < total {
						for j, l := range near {
							for _, t := range l {
								pair := spelling{w, text(x.segs[j].word(t))}
								if len(alternatives[part]) < 16 && !slices.Contains(alternatives[part], pair) {
									alternatives[part] = append(alternatives[part], pair)
								}
							}
						}
					}
				}
			}
		}
	})
	if hints != nil {
		for _, list := range alternatives {
			*hints = append(*hints, list...)
		}
	}
	scores := parts[0]
	for _, more := range parts[1:] {
		for i := range scores {
			for d, v := range more[i] {
				scores[i][d] += v
			}
		}
	}
	top := newBest(limit, func(a, b hit) int { return cmp.Or(cmp.Compare(b.score, a.score), newer(a, b)) }) // 同样的话说过好几次，最近的在前
	for n, s := range x.segs {
		most, owner := float32(0), -1
		done := func() {
			if most > 0 && ok[n][owner] {
				top.add(hit{slot: slot{s, owner}, t: s.time(owner), score: most})
			}
		}
		for d, v := range scores[n] { // 同一个会话的段落总是连着的
			if v > 0 {
				if o := u32(s.owner, d); o != owner {
					done()
					owner, most = o, 0
				}
				most = max(most, v)
			}
		}
		done()
	}
	return top.trim()
}

// 每块里等于 w 的词；prefix 时是以 w 开头的词。few、many：含有它们的段落数至少、至多是多少
// 把一个词的得分加到出现过它的每个段落上。和 each 一样地读，写成一个循环是因为常见词有几十万条
func (s *segment) score(term int, rare float32, scores, norms []float32) {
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
		if weight > 0 {
			f := float32(weight) / 2
			scores[doc] += rare * f * 2.2 / (f + norms[doc])
		}
	}
}

func (x *index) lists(w string, prefix bool) (out [][]int, few, many int) {
	out = make([][]int, len(x.segs))
	for i, s := range x.segs {
		for _, w := range []string{w, folded + w} {
			for t, end := s.find(w, prefix); t < end; t++ {
				if u32(s.inDocs, t) > 0 {
					out[i] = append(out[i], t)
				}
			}
		}
	}
	few, many = x.count(out)
	return
}

func (x *index) count(lists [][]int) (few, many int) {
	for i, s := range x.segs {
		most := 0
		for _, t := range lists[i] {
			n := u32(s.inDocs, t)
			most, many = max(most, n), many+n
		}
		few += most
	}
	return
}

// 拼写容错：和 w 只差一两处（多、少、换一个字母，或相邻两个颠倒）的词。没有就返回 nil。
// shortcut: 首字母要对，这样只用看词表的一小段；首字母也常打错时再扩大
func (x *index) similar(w string, prefix bool, typed int) [][]int {
	if len(w) < 4 || strings.IndexFunc(w, func(c rune) bool { return c > unicode.MaxASCII || !unicode.IsLetter(c) }) >= 0 {
		return nil // 太短的到处都像；数字和编号差一位就是另一个东西
	}
	limit := 1
	if len(w) >= 8 {
		limit = 2
	}
	type near struct{ seg, term, far, docs int }
	var found []near
	for i, s := range x.segs {
		from := sort.Search(s.terms, func(i int) bool { return string(s.word(i)) >= w[:1] })
		for t := from; t < s.terms; t++ {
			v := s.word(t)
			if v[0] != w[0] {
				break
			}
			if len(v) < len(w)-limit || !prefix && len(v) > len(w)+limit || u32(s.inDocs, t) == 0 {
				continue
			}
			if d := distance(w, v[:min(len(v), len(w)+limit)], limit, prefix); d > 0 && d <= limit {
				found = append(found, near{i, t, d, u32(s.inDocs, t)})
			}
		}
	}
	closest := limit + 1
	for _, common := range []int{2, typed} { // 先找常见的词，免得拿另一个错字来凑；没有再看比它多见的
		for _, n := range found {
			if n.docs > common {
				closest = min(closest, n.far)
			}
		}
		if closest <= limit {
			break
		}
	}
	var out [][]int
	for _, n := range found {
		if n.far == closest {
			if out == nil {
				out = make([][]int, len(x.segs))
			}
			out[n.seg] = append(out[n.seg], n.term)
		}
	}
	return out
}

// a 变成 b 要改几处；prefix 时 b 的后面可以多出一截。超过 limit 就提前返回
func distance(a string, b []byte, limit int, prefix bool) int {
	const width = 48
	if len(a) >= width || len(b) >= width {
		return limit + 1
	}
	var rows [3][width]int
	before, last, now := &rows[0], &rows[1], &rows[2]
	for i := range len(a) + 1 {
		last[i] = i
	}
	out := limit + 1
	if prefix {
		out = min(out, len(a))
	}
	for j := 1; j <= len(b); j++ { // 一列对应 b 的前 j 个字母
		now[0] = j
		least := j
		for i := 1; i <= len(a); i++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			now[i] = min(last[i]+1, now[i-1]+1, last[i-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				now[i] = min(now[i], before[i-2]+1)
			}
			least = min(least, now[i])
		}
		if prefix || j == len(b) {
			out = min(out, now[len(a)])
		}
		if least > limit {
			break
		}
		before, last, now = last, now, before
	}
	if !prefix && len(b) == 0 {
		return len(a)
	}
	return out
}

// 合并两路。多个词：标题路径全中的在前，其余按相关度；单个词没有相关度可比，按最近活动
func (x *index) search(q query, limit int) []*session {
	return x.searchMode(q, limit, true)
}
func (x *index) searchMode(q query, limit int, explain bool) []*session {
	ok, terms := x.allowed(q), strings.Fields(lower(q.text))
	var merged []hit
	var near []spelling
	var hints *[]spelling
	if explain {
		hints = &near
	}
	if len(terms) == 0 {
		merged = recent(x, ok, limit+limit/4, q.project)
	} else {
		var a, b []hit
		// All literal hits precede BM25 for a one-word query. For a
		// common term try to fill the page before allocating passage scores.
		// Archives and duplicate IDs still need the full merge.
		dense := false
		if len(terms) == 1 && len(q.rules) == 0 && archive == "" {
			prefix := explain && len(terms[0]) >= 4 && asciiEnd.MatchString(terms[0])
			_, few, _ := x.lists(terms[0], prefix)
			dense = few >= max(3, limit)
		}
		if dense {
			a = x.exact(terms, ok, limit, q.project)
			ids := make(map[string]bool, len(a))
			for _, h := range a {
				ids[text(h.seg.field(h.i, fID))] = true
			}
			if len(ids) < limit {
				b = x.relevantWith(q.text, ok, limit, hints)
			}
		} else {
			both := make(chan struct{})
			go func() { b = x.relevantWith(q.text, ok, limit, hints); close(both) }()
			a = x.exact(terms, ok, limit, q.project)
			<-both
		}
		top := len(a)
		if len(terms) > 1 {
			for top = 0; top < len(a) && a[top].tier == 0; {
				top++
			}
		}
		merged = slices.Concat(a[:top], b, a[top:])
	}
	here := map[string]bool{}
	for _, h := range merged {
		if archive != "" && !inArchive(text(h.seg.field(h.i, fFile))) {
			here[text(h.seg.field(h.i, fID))] = true
		}
	}
	// 归档里拷回本地的会话有两份，本地优先
	var out []*session
	seen := map[string]bool{}
	for _, h := range merged {
		s := h.seg.session(h.i)
		if seen[s.id] || s.archived() && here[s.id] {
			continue
		}
		seen[s.id] = true
		s.near = near
		if len(q.toolTerms) > 0 {
			s.toolMatch = toolHit(s, q.toolTerms)
		}
		if out = append(out, s); len(out) == limit {
			break
		}
	}
	return out
}

func (s *session) archived() bool { return inArchive(s.file) }

func (x *index) byID(prefix string) (*session, error) {
	var found []*session
	for _, s := range x.segs {
		for i := range s.sessions {
			if !s.dead[i] && !s.is(i, isHidden) && prefix != "" && strings.HasPrefix(text(s.field(i, fID)), prefix) {
				found = append(found, s.session(i))
			}
		}
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("没有这个会话：%s", prefix)
	}
	at := func(yes bool) int {
		if yes {
			return 0
		}
		return 1
	}
	slices.SortFunc(found, func(a, b *session) int { // 写全了的在前，本地的在归档前，新的在前
		return cmp.Or(at(a.id == prefix)-at(b.id == prefix), at(!a.archived())-at(!b.archived()), cmp.Compare(b.t, a.t))
	})
	for _, s := range found {
		if s.id != found[0].id && found[0].id != prefix {
			return nil, fmt.Errorf("%s 对应多个会话，请多写几位", prefix)
		}
	}
	return found[0], nil
}
