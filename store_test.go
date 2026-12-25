package main

import (
	"bytes"
	"database/sql"
	"fmt"
	"maps"
	"math/rand"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

type fakeSession struct {
	row    int64
	title  string
	chunks []chunk
}

// 随机造会话：常见词、少见词、中文、带标点的编号混在一起
func fakeSessions(r *rand.Rand, from, n int) (out []fakeSession) {
	words := []string{"the", "the", "the", "fix", "login", "Login-Page", "JY-1234", "oauth2", "é", "café", "cafe", "订单失败", "排查订单", "的", "checkout页面", "テスト", "go.mod", "go", "mod", "x"}
	some := func(n int) string {
		var s []string
		for range n {
			s = append(s, words[r.Intn(len(words))])
		}
		return strings.Join(s, []string{" ", "，", ""}[r.Intn(3)])
	}
	for i := range n {
		s := fakeSession{row: int64(from + i), title: some(1 + r.Intn(3))}
		for range 1 + r.Intn(4) {
			s.chunks = append(s.chunks, chunk{r.Intn(2) == 0, some(1 + r.Intn(12))})
		}
		out = append(out, s)
	}
	return
}

func fakeIndex(segs ...*segment) (*index, [][]bool) {
	x := &index{segs: segs}
	return x, x.allowed(query{})
}

func finished(b *builder) *segment {
	if err := b.finish(); err != nil {
		panic(err)
	}
	s, err := parseSegment("", b.out.(*bytes.Buffer).Bytes())
	if err != nil {
		panic(err)
	}
	return s
}

func fakeSegment(list []fakeSession) *segment {
	b := newBuilder(&bytes.Buffer{})
	for _, s := range list {
		b.add(&session{id: fmt.Sprint(s.row), title: s.title, t: s.row}, uint64(s.row), false, s.chunks)
	}
	return finished(b)
}

func rowOf(h hit) int64 { return int64(h.seg.stamp(h.i)) }

// 同一批会话的几种存法，结果都要和标准答案一致
func layouts(list, gone []fakeSession) map[string][]*segment {
	split := []*segment{fakeSegment(list[:20]), fakeSegment(list[20:21]), fakeSegment(list[21:])}
	dead := fakeSegment(gone)
	for i := range dead.dead {
		dead.dead[i] = true
	}
	whole := newBuilder(&bytes.Buffer{})
	for _, s := range append(slices.Clone(split), dead) {
		whole.merge(s)
	}
	return map[string][]*segment{"一块": {fakeSegment(list)}, "几块": split, "合并后": {finished(whole)}, "作废的还没清掉": append(slices.Clone(split), dead)}
}

func Test相关度和SQLite的BM25一致(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	list, gone := fakeSessions(r, 1, 60), fakeSessions(r, 100, 9)
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("CREATE VIRTUAL TABLE f USING fts5(title, mine, reply)"); err != nil {
		t.Fatal(err)
	}
	spaced := func(s string) string {
		return strings.Join(slices.Collect(tokens(unaccent(strings.ToLower(s)))), " ")
	}
	for _, s := range list {
		for i, c := range s.chunks {
			text := []string{"", ""}
			text[map[bool]int{true: 0, false: 1}[c.mine]] = spaced(c.text)
			if _, err := db.Exec("INSERT INTO f(rowid, title, mine, reply) VALUES(?,?,?,?)", s.row*100+int64(i), spaced(s.title), text[0], text[1]); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, q := range []string{"login", "fix login", "订单", "排查 失败", "cafe", "café 订单 oauth", "JY-1234 页面 fix", "テスト 单", "没有 这个", "the"} {
		var match []string
		for w := range tokens(unaccent(strings.ToLower(q))) {
			match = append(match, `"`+w+`"`)
		}
		if asciiEnd.MatchString(strings.Trim(match[len(match)-1], `"`)) {
			match[len(match)-1] += "*"
		}
		want := map[int64]float64{}
		rows, err := db.Query("SELECT rowid/100, bm25(f, 2, 1.5, 1) FROM f WHERE f MATCH ?", strings.Join(match, " OR "))
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var row int64
			var score float64
			rows.Scan(&row, &score)
			if -score > .001 { // 一半以上段落都有的词，SQLite 给一个接近 0 的分，我们直接不算
				want[row] = max(want[row], -score)
			}
		}
		for name, segs := range layouts(list, gone) {
			x, ok := fakeIndex(segs...)
			got := x.relevant(q, ok, 1000)
			if len(got) != len(want) {
				t.Errorf("%s 搜 %q：找到 %d 个，应为 %d", name, q, len(got), len(want))
			}
			last, lastRow := 1e9, int64(0)
			for _, h := range got {
				if name == "作废的还没清掉" { // 作废的段落仍计入词的稀有度，分数会差一点，只看找得全不全
					last = 0
				}
				score := want[rowOf(h)]
				if last > 0 && score > last+1e-4 || score == 0 {
					t.Errorf("%s 搜 %q：会话 %d 的位置不对（%f 排在 %f 后面）", name, q, rowOf(h), score, last)
				}
				if score == last && rowOf(h) > lastRow { // 造的会话行号越大越新
					t.Errorf("%s 搜 %q：会话 %d 和 %d 同分，应为最近的在前", name, q, lastRow, rowOf(h))
				}
				last, lastRow = score, rowOf(h)
			}
		}
	}
}

func Test字面命中和逐字查找一致(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	list, gone := fakeSessions(r, 1, 60), fakeSessions(r, 100, 9)
	for _, q := range []string{"login", "ogi", "LOGIN", "订单", "单", "订单失", "JY-12", "y-1", "é", "e", "cafe", "café", "go.mod", "checkout页", "テス", "the 订单", "x fix login", "-", "没有"} {
		terms := strings.Fields(lower(q))
		want := map[int64]int{}
	next:
		for _, s := range list {
			tier := 0
			for _, term := range terms {
				at := nowhere
				if strings.Contains(strings.ToLower(s.title), term) {
					at = 0
				}
				for _, c := range s.chunks {
					if strings.Contains(strings.ToLower(c.text), term) {
						at = min(at, map[bool]int{true: 1, false: 2}[c.mine])
					}
				}
				if at == nowhere {
					continue next
				}
				tier = max(tier, at)
			}
			want[s.row] = tier
		}
		for name, segs := range layouts(list, gone) {
			x, ok := fakeIndex(segs...)
			got := map[int64]int{}
			loose := false
			for _, h := range x.literal(terms, ok) {
				got[rowOf(h)] = h.tier
				loose = loose || h.check
			}
			for row, tier := range want { // 需要核对原文的可以多给，不能漏
				if at, ok := got[row]; !ok || at > tier || at < tier && !loose {
					t.Errorf("%s 搜 %q：会话 %d 应在第 %d 档，得到 %d %v", name, q, row, tier, at, ok)
				}
			}
			if !loose && !maps.Equal(got, want) {
				t.Errorf("%s 搜 %q：得到 %v，应为 %v", name, q, got, want)
			}
		}
	}
}

func Test长消息切段后照样搜得到(t *testing.T) {
	for _, word := range []string{"订单", "checkout", "go.mod", "看订单失败", "改checkout页"} {
		for pad := range 14 { // 让它落在切口附近的各个位置
			text := strings.Repeat("。", 588+pad) + word + strings.Repeat("。", 600)
			x, ok := fakeIndex(fakeSegment([]fakeSession{{1, "", chunks(&parsed{prompts: []string{text}})}}))
			if len(x.literal([]string{word}, ok)) != 1 {
				t.Errorf("%s 前面有 %d 个字时搜不到", word, 588+pad)
			}
		}
	}
	if n := len(chunks(&parsed{prompts: []string{strings.Repeat("长", 2000)}})); n != 3 { // 没有边界可找时照样切
		t.Errorf("2000 字切成了 %d 段", n)
	}
}

func Test切词(t *testing.T) {
	for in, want := range map[string]string{
		"排查订单 a1_b2":        "排查 查订 订单 a1 b2",
		"改checkout页":        "改 checkout 页",
		"テスト・주문을 é":         "テス スト 주문 문을 é",
		"JY-1234，go.mod。单":  "JY 1234 go mod 单",
		"":                  "",
		"e\u0301te\u0301 x": "e\u0301te\u0301 x",
	} {
		if got := strings.Join(slices.Collect(tokens(in)), " "); got != want {
			t.Errorf("%q 切成 %q，应为 %q", in, got, want)
		}
	}
	if got := unaccent("Été e\u0301 ñ 中文 ø"); got != "Ete e n 中文 ø" {
		t.Error(got)
	}
}

// 数字编码的边界：段落号差、权重超过一个字节时也要读得回来
func Test列表编码(t *testing.T) {
	b := newBuilder(&bytes.Buffer{})
	want := map[int]int{0: 1, 127: 127, 255: 128, 256: 300, 70000: 5}
	for _, doc := range slices.Sorted(maps.Keys(want)) {
		b.list("w").add(doc, want[doc])
	}
	got := map[int]int{}
	finished(b).each(0, func(doc, weight int) { got[doc] = weight })
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("读回 %v，应为 %v", got, want)
	}
}

// 候选很多时只核对够显示的那些，结果仍要和逐字查找一致。它要改 home，所以不和别的测试并行
func Test候选很多时和逐字查找一致(t *testing.T) {
	w, r := newWorld(t), rand.New(rand.NewSource(3))
	words := []string{"go.mod", "go", "mod", "go mod", "a.b", "a", "b", "24/7", "24", "7", "看订单失败", "看订单", "单失败", "。"}
	type fake struct {
		id    string
		texts [3]string // 标题和目录、你说的话、回复
	}
	var list []fake
	for n := range 400 {
		some := func() string {
			var s []string
			for range r.Intn(4) {
				s = append(s, words[r.Intn(len(words))])
			}
			return strings.Join(s, " ")
		}
		f, at := fake{id: fmt.Sprintf("%08d-0000-4000-8000-00000000abcd", n)}, fmt.Sprintf("2026-12-07T%02d:%02d:00Z", n/60, n%60)
		title, said, reply := some()+" 。", some(), some()
		if r.Intn(4) > 0 { // 多数会话只在正文里有
			title = "。"
		}
		if n%3 == 0 { // 标题里拆开的每截都有，连着的只在回复里：会先被核对，再往后排
			title, reply = "go mod a b 24 7 看订单 单失败 。", "go.mod a.b 24/7 看订单失败"
		}
		f.texts = [3]string{title + " " + w.repo, title + "\n" + said, reply}
		file := []M{{"type": "session", "id": f.id, "cwd": w.repo}, piMessage(at, title)}
		if said != "" {
			file = append(file, piMessage(at, said))
		}
		answer := piMessage(at, reply+" 。")
		answer["message"].(M)["role"] = "assistant"
		w.write(fmt.Sprintf("%s/.pi/agent/sessions/many/%d.jsonl", w.home, n), jsonl(append(file, answer)...))
		list = append(list, f)
	}
	w.run("--json") // 建索引
	home = w.home
	defer func() { home = os.Getenv("HOME") }()
	x, err := openIndex()
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"go.mod", "a.b", ".b", "24/7", ".mo", "看订单失败", "单失", "a.b 看订单 a"} {
		var want []string
		for tier := range 3 {
			for _, f := range slices.Backward(list) { // 越靠后的越新
				worst := 0
				for _, term := range strings.Fields(q) {
					at := slices.IndexFunc(f.texts[:], func(t string) bool { return strings.Contains(t, term) })
					if at < 0 {
						at = nowhere
					}
					worst = max(worst, at)
				}
				if worst == tier {
					want = append(want, f.id)
				}
			}
		}
		for _, limit := range []int{1, 3, 10, 30, 100, 1000} {
			var got []string
			for _, h := range x.exact(strings.Fields(q), x.allowed(query{}), limit, nil) {
				got = append(got, text(h.seg.field(h.i, fID)))
			}
			if short := want[:min(limit, len(want))]; len(want) == 0 || !slices.Equal(got, short) {
				t.Errorf("搜 %q 取 %d 条\n得到 %v\n应为 %v", q, limit, got, short)
			}
		}
	}
}

// 日常用的那种查找和逐个比对的结果要一致
func Test不分大小写的查找和拼写距离(t *testing.T) {
	r := rand.New(rand.NewSource(4))
	some := func(from string, n int) string {
		letters := []rune(from)
		var s []rune
		for range n {
			s = append(s, letters[r.Intn(len(letters))])
		}
		return string(s)
	}
	for range 20000 {
		text, term := some("abABx.中é ", r.Intn(30)), some("abx.中é", 1+r.Intn(4))
		if got, want := indexFold([]byte(text), term), strings.Index(lower(text), term); got != want {
			t.Fatalf("在 %q 里找 %q 得到 %d，应为 %d", text, term, got, want)
		}
	}
	var slow func(a, b string) int // 多、少、换一个字母，或相邻两个颠倒
	slow = func(a, b string) int {
		if a == "" || b == "" {
			return len(a) + len(b)
		}
		cost := 1
		if a[0] == b[0] {
			cost = 0
		}
		d := min(slow(a[1:], b)+1, slow(a, b[1:])+1, slow(a[1:], b[1:])+cost)
		if len(a) > 1 && len(b) > 1 && a[0] == b[1] && a[1] == b[0] {
			d = min(d, slow(a[2:], b[2:])+1)
		}
		return d
	}
	for range 3000 {
		a, b := some("abc", 1+r.Intn(5)), some("abc", r.Intn(7))
		whole, front := slow(a, b), 99
		for i := range len(b) + 1 {
			front = min(front, slow(a, b[:i]))
		}
		for limit := 1; limit <= 2; limit++ {
			if got := distance(a, []byte(b), limit, false); min(got, limit+1) != min(whole, limit+1) {
				t.Fatalf("%q 到 %q 得到 %d，应为 %d", a, b, got, whole)
			}
			if got := distance(a, []byte(b), limit, true); min(got, limit+1) != min(front, limit+1) {
				t.Fatalf("%q 到 %q 的开头得到 %d，应为 %d", a, b, got, front)
			}
		}
	}
}

func Test日期筛选(t *testing.T) {
	now := time.Date(2026, 3, 31, 15, 0, 0, 0, time.Local)
	at := func(day, hour int) int64 { return time.Date(2026, 3, day, hour, 0, 0, 0, time.Local).UnixMilli() }
	b := newBuilder(&bytes.Buffer{})
	times := []int64{at(31, 14), at(31, 1), at(30, 23), at(28, 12), at(2, 0), at(1, 0) - 86400e3*40}
	for _, t := range times {
		b.add(&session{t: t}, 1, false, nil)
	}
	s := finished(b)
	for v, want := range map[string]string{"today": "110000", "yesterday": "001000", "week": "111100", "month": "111110", "<2h": "100000", ">2h": "011111", "<4d": "111100", ">1w": "000011", "<1mo": "111110", "<1y": "111111", "<90m": "100000"} {
		f, got := byDate(v, now), ""
		for i := range times {
			got += map[bool]string{true: "1", false: "0"}[f(s, i)]
		}
		if got != want {
			t.Errorf("date:%s 得到 %s，应为 %s", v, got, want)
		}
	}
	for _, v := range []string{"", "<", "<d", "<3", "<3x", "3d", "明天", "<99999999999999999999d"} {
		if byDate(v, now) != nil {
			t.Errorf("date:%s 不该认", v)
		}
	}
	q := parseQuery("date:明天 登录 agent:nobody dir: agent:pi, a:b", now)
	if q.text != "date:明天 登录 agent:nobody a:b" || len(q.rules) != 1 {
		t.Errorf("%q %d", q.text, len(q.rules))
	}
}
