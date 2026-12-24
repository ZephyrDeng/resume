// bench 用公开评测集 LongMemEval-S 比较几个会话搜索工具：把对话写成 Claude Code 会话文件，
// 在临时 HOME 里让每个工具搜同样的词，看含答案的会话排第几、花多久。用法见 README.md。
package main

import (
	"crypto/sha1"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

const dataURL = "https://huggingface.co/datasets/xiaowu0162/longmemeval-cleaned/resolve/main/longmemeval_s_cleaned.json"

type message struct{ Role, Content string }

type question struct {
	ID       string      `json:"question_id"`
	Text     string      `json:"question"`
	Answers  []string    `json:"answer_session_ids"`
	Sessions []string    `json:"haystack_session_ids"`
	Dates    []string    `json:"haystack_dates"`
	Bodies   [][]message `json:"haystack_sessions"`
}

type style struct {
	name string
	of   func(question) string
}

type tool struct {
	name, bin string
	index     []string // 单独的建索引命令；空表示第一次搜索时自动建
	search    func(q string) []string
	ids       *regexp.Regexp // 从 JSON 输出里按顺序取会话 id
}

const uuid = `([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})`

func main() {
	dir := flag.String("dir", "", "工作目录，放数据集、会话文件和各工具的索引（约 2 GB）")
	per := flag.Bool("haystack", false, "论文的做法：每题只在自己的约 48 个会话里找；默认在全部约 1.9 万个会话里找")
	limit := flag.Int("n", 0, "只跑前 n 题")
	resume := flag.String("resume", "resume", "resume 的路径")
	previous := flag.String("previous", "", "交替测另一个 resume，使用独立 HOME 和索引（全量模式）")
	fr := flag.String("fr", "", "fast-resume 的路径，不填就不测")
	cass := flag.String("cass", "", "cass 的路径，不填就不测")
	flag.Parse()
	if *dir == "" {
		log.Fatal("缺少 -dir")
	}
	root, err := filepath.Abs(*dir)
	check(err)
	qs := load(root)
	pool := root + "/home"
	bodies := writeSessions(pool, qs)
	bm := newBM25(bodies)
	qs = slices.DeleteFunc(qs, func(q question) bool { return strings.HasSuffix(q.ID, "_abs") }) // 这些题没有答案可找
	if *limit > 0 {
		qs = qs[:min(*limit, len(qs))]
	}

	tools := []tool{
		{"resume", *resume, nil, func(q string) []string { return []string{"--json", "--", q} }, regexp.MustCompile(`"id":"` + uuid)},
		{"fast-resume", *fr, nil, func(q string) []string { return []string{"--json", "--limit", "20", "--", q} }, regexp.MustCompile(`"id":"` + uuid)},
		// 它按消息返回，多取一些再按会话去重
		{"cass", *cass, []string{"index", "--full", "--json"}, func(q string) []string {
			return []string{"search", "--json", "--fields", "minimal", "--limit", "200", "--", q}
		}, regexp.MustCompile(`"source_path":\s*"[^"]*/` + uuid)},
	}
	homeOf := func(t tool) string {
		if t.name == "previous" {
			return root + "/previous"
		}
		return pool
	}
	if *previous != "" {
		if *per {
			log.Fatal("-previous requires full pool mode")
		}
		prev := tools[0]
		prev.name = "previous"
		prev.bin = *previous
		tools = append(tools, prev)
		check(os.MkdirAll(homeOf(prev), 0700))
		dst := homeOf(prev) + "/.claude"
		if err := os.Symlink(pool+"/.claude", dst); err != nil {
			target, e := os.Readlink(dst)
			check(e)
			if target != pool+"/.claude" {
				log.Fatal("unexpected previous corpus path")
			}
		}
	}
	styles := []style{{"原问句", func(q question) string { return q.Text }}, {"3 个词", func(q question) string { return bm.rarest(q.Text, 3) }}}

	fmt.Printf("%d 题，%d 个会话，%s\n\n", len(qs), len(bodies), map[bool]string{true: "每题只在自己的会话里找", false: "在全部会话里找"}[*per])
	fmt.Println("| 工具 | 查询 | 第 1 名 | 前 5 | 前 10 | 前 5 含全部答案 | 搜索中位数 | p95 |\n|---|---|---|---|---|---|---|---|")
	show := func(name, style string, s score, times []time.Duration) {
		speed := "– | –"
		if len(times) > 0 {
			slices.Sort(times)
			speed = fmt.Sprintf("%d ms | %d ms", times[len(times)/2].Milliseconds(), times[len(times)*95/100].Milliseconds())
		}
		n := float64(s.n) / 100
		fmt.Printf("| %s | %s | %.1f%% | %.1f%% | %.1f%% | %.1f%% | %s |\n", name, style, float64(s.top1)/n, float64(s.top5)/n, float64(s.top10)/n, float64(s.all5)/n, speed)
	}
	for _, st := range styles {
		var s score
		for _, q := range qs {
			var only []string
			if *per {
				only = q.Sessions
			}
			s.add(q, bm.search(st.of(q), only))
		}
		show("BM25 基线", st.name, s, nil)
	}
	var notes []string
	tools = slices.DeleteFunc(tools, func(t tool) bool { return t.bin == "" })
	for i := range tools {
		t := &tools[i]
		t.bin, err = exec.LookPath(t.bin)
		check(err)
		if !*per {
			start, first := time.Now(), t.index
			if first == nil {
				first = t.search("warm up")
			}
			_, rss := t.run(homeOf(*t), first)
			notes = append(notes, fmt.Sprintf("%s：建索引 %.0f 秒，内存峰值 %d MB", t.name, time.Since(start).Seconds(), rss>>20))
		}
		if *per {
			for i, s := range t.each(root, qs, styles) {
				show(t.name, styles[i].name, s, nil)
			}
		}
	}
	if *per {
		return
	}
	words := make([][]string, len(styles))
	for i, st := range styles {
		for _, q := range qs {
			words[i] = append(words[i], st.of(q))
		}
	}
	for i := range qs {
		qs[i].Bodies = nil
	}
	bodies, bm, styles[1].of = nil, nil, nil
	debug.FreeOSMemory() // 自己占着几 GB 时，每次启动子进程都要多花十几毫秒
	for i, st := range styles {
		scores, times, peaks := make([]score, len(tools)), make([][]time.Duration, len(tools)), make([]int64, len(tools))
		for j, q := range qs { // 一条一条跑，各工具轮流，机器忙起来时一起慢
			for n := range tools {
				k := n
				if j%2 == 1 {
					k = len(tools) - 1 - n
				}
				t := tools[k]
				start := time.Now()
				out, rss := t.run(homeOf(t), t.search(words[i][j]))
				times[k], peaks[k] = append(times[k], time.Since(start)), max(peaks[k], rss)
				scores[k].add(q, t.parse(out))
			}
		}
		for k, t := range tools {
			notes = append(notes, fmt.Sprintf("%s：搜「%s」内存峰值 %d MB", t.name, st.name, peaks[k]>>20))
			show(t.name, st.name, scores[k], times[k])
		}
	}
	fmt.Println("\n" + strings.Join(notes, "\n"))
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func load(root string) (qs []question) {
	file := root + "/longmemeval_s_cleaned.json"
	if _, err := os.Stat(file); err != nil {
		fmt.Fprintln(os.Stderr, "下载数据集（277 MB）…")
		check(os.MkdirAll(root, 0o755))
		res, err := http.Get(dataURL)
		check(err)
		defer res.Body.Close()
		if res.StatusCode != 200 {
			log.Fatal(res.Status)
		}
		f, err := os.Create(file + ".part")
		check(err)
		_, err = io.Copy(f, res.Body)
		check(err)
		check(f.Close())
		check(os.Rename(file+".part", file))
	}
	b, err := os.ReadFile(file)
	check(err)
	check(json.Unmarshal(b, &qs))
	return
}

func toUUID(id string) string {
	h := fmt.Sprintf("%x", sha1.Sum([]byte(id)))
	return h[:8] + "-" + h[8:12] + "-4" + h[12:15] + "-8" + h[15:18] + "-" + h[18:30]
}

func sessionFile(home, id string) string {
	return home + "/.claude/projects/-work/" + toUUID(id) + ".jsonl"
}

// 每个会话写一个文件，返回 会话号 → 全文
func writeSessions(home string, qs []question) map[string]string {
	bodies := map[string]string{}
	check(os.MkdirAll(home+"/.claude/projects/-work", 0o755))
	for _, q := range qs {
		for i, id := range q.Sessions {
			if _, ok := bodies[id]; ok {
				continue
			}
			var text strings.Builder
			for _, m := range q.Bodies[i] {
				text.WriteString(m.Content + "\n")
			}
			bodies[id] = text.String()
			file := sessionFile(home, id)
			if _, err := os.Stat(file); err == nil {
				continue
			}
			at, err := time.Parse("2006/01/02 (Mon) 15:04", q.Dates[i])
			check(err)
			var out strings.Builder
			enc := json.NewEncoder(&out)
			for n, m := range q.Bodies[i] {
				at = at.Add(time.Second)
				check(enc.Encode(map[string]any{"type": m.Role, "sessionId": toUUID(id), "uuid": toUUID(fmt.Sprint(id, n)), "isSidechain": false, "userType": "external",
					"cwd": "/work", "version": "2.0.0", "timestamp": at.Format(time.RFC3339),
					"message": map[string]any{"role": m.Role, "content": []map[string]string{{"type": "text", "text": m.Content}}}}))
			}
			check(os.WriteFile(file, []byte(out.String()), 0o644))
			check(os.Chtimes(file, at, at)) // 有的工具用文件时间当会话时间
		}
	}
	return bodies
}

// 环境里只留 HOME 和基本 PATH，免得读到本机的真实会话和配置
func (t tool) run(home string, args []string) (out string, rss int64) {
	c := exec.Command(t.bin, args...)
	c.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "TERM=dumb", "LANG=en_US.UTF-8"}
	c.Dir = home
	b, err := c.Output()
	if _, exited := err.(*exec.ExitError); err != nil && !exited { // 有的工具没结果时以非零退出
		log.Fatal(err)
	}
	if u, ok := c.ProcessState.SysUsage().(*syscall.Rusage); ok {
		rss = int64(u.Maxrss)
		if runtime.GOOS == "linux" {
			rss <<= 10
		}
	}
	return string(b), rss
}

func (t tool) parse(out string) (ids []string) {
	for _, m := range t.ids.FindAllStringSubmatch(out, -1) {
		if !slices.Contains(ids, m[1]) {
			ids = append(ids, m[1])
		}
	}
	return
}

// 每题一个独立的 HOME，会话文件是复制的（建过硬链接的文件，在 APFS 上以后每次查询都慢几倍，会拖累全量那组的计时）；建一次索引，搜各种查询
func (t tool) each(root string, qs []question, styles []style) []score {
	total := make([]score, len(styles))
	var mu sync.Mutex
	var wg sync.WaitGroup
	next := make(chan question)
	for range 3 {
		wg.Go(func() {
			for q := range next {
				home, err := os.MkdirTemp(root, "q-")
				check(err)
				check(os.MkdirAll(home+"/.claude/projects/-work", 0o755))
				for _, id := range q.Sessions {
					from, to := sessionFile(root+"/home", id), sessionFile(home, id)
					st, err := os.Stat(from)
					check(err)
					b, err := os.ReadFile(from)
					check(err)
					check(os.WriteFile(to, b, 0o644))
					check(os.Chtimes(to, st.ModTime(), st.ModTime()))
				}
				if t.index != nil {
					t.run(home, t.index)
				}
				for i, st := range styles {
					out, _ := t.run(home, t.search(st.of(q)))
					mu.Lock()
					total[i].add(q, t.parse(out))
					mu.Unlock()
				}
				os.RemoveAll(home)
			}
		})
	}
	for _, q := range qs {
		next <- q
	}
	close(next)
	wg.Wait()
	return total
}

type score struct{ n, top1, top5, top10, all5 int }

func (s *score) add(q question, got []string) {
	best, in5 := math.MaxInt, 0
	for _, a := range q.Answers {
		if i := slices.Index(got, toUUID(a)); i >= 0 {
			best = min(best, i)
			if i < 5 {
				in5++
			}
		}
	}
	s.n++
	for _, x := range []struct {
		p  *int
		ok bool
	}{{&s.top1, best < 1}, {&s.top5, best < 5}, {&s.top10, best < 10}, {&s.all5, in5 == len(q.Answers)}} {
		if x.ok {
			*x.p++
		}
	}
}

// 教科书式 BM25：整场会话当一篇文档，不分段、不加权
type bm25 struct {
	ids   []string
	size  []float64
	avg   float64
	posts map[string]map[int]float64 // 词 → 会话 → 次数
}

var word = regexp.MustCompile(`[a-z0-9]+`)

func newBM25(bodies map[string]string) *bm25 {
	b := &bm25{posts: map[string]map[int]float64{}}
	for id := range bodies {
		b.ids = append(b.ids, id)
	}
	slices.Sort(b.ids)
	for i, id := range b.ids {
		ws := word.FindAllString(strings.ToLower(bodies[id]), -1)
		b.size = append(b.size, float64(len(ws)))
		b.avg += float64(len(ws)) / float64(len(b.ids))
		for _, w := range ws {
			if b.posts[w] == nil {
				b.posts[w] = map[int]float64{}
			}
			b.posts[w][i]++
		}
	}
	return b
}

// only 不为空时只在这些会话里找，词的稀有度也只按它们算
func (b *bm25) search(q string, only []string) (out []string) {
	in := map[int]bool{}
	for _, id := range only {
		i, _ := slices.BinarySearch(b.ids, id)
		in[i] = true
	}
	n, avg := float64(len(b.ids)), b.avg
	if only != nil {
		n, avg = float64(len(in)), 0
		for i := range in {
			avg += b.size[i] / n
		}
	}
	got := map[int]float64{}
	for _, w := range word.FindAllString(strings.ToLower(q), -1) {
		df := 0.0
		for i := range b.posts[w] {
			if only == nil || in[i] {
				df++
			}
		}
		for i, tf := range b.posts[w] {
			if only == nil || in[i] {
				got[i] += math.Log(1+(n-df+.5)/(df+.5)) * tf * 2.5 / (tf + 1.5*(.25+.75*b.size[i]/avg))
			}
		}
	}
	var order []int
	for i := range got {
		order = append(order, i)
	}
	slices.SortFunc(order, func(x, y int) int {
		if got[x] != got[y] {
			if got[x] > got[y] {
				return -1
			}
			return 1
		}
		return x - y
	})
	for _, i := range order[:min(len(order), 20)] {
		out = append(out, toUUID(b.ids[i]))
	}
	return
}

// 问句里最少见的 n 个词，保持原来的先后
func (b *bm25) rarest(q string, n int) string {
	var ws []string
	for _, w := range word.FindAllString(strings.ToLower(q), -1) {
		if len(w) > 2 && len(b.posts[w]) > 0 && !slices.Contains(ws, w) {
			ws = append(ws, w)
		}
	}
	rare := slices.Clone(ws)
	slices.SortStableFunc(rare, func(x, y string) int { return len(b.posts[x]) - len(b.posts[y]) })
	rare = rare[:min(n, len(rare))]
	return strings.Join(slices.DeleteFunc(ws, func(w string) bool { return !slices.Contains(rare, w) }), " ")
}
