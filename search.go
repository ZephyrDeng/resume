package main

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
)

type session struct {
	row                                 int64
	file, id, agent, cwd, branch, title string
	t                                   int64
	yolo                                bool
	prompts, replies                    string // 只在 load 之后有值
}

func (s *session) archived() bool { return inArchive(s.file) }

func (s *session) load(db *sql.DB) error {
	return db.QueryRow("SELECT prompts, replies FROM s WHERE rowid=?", s.row).Scan(&s.prompts, &s.replies)
}

const cols = "rowid,file,id,agent,cwd,branch,title,t,yolo"

func (s *session) fields() []any {
	return []any{&s.row, &s.file, &s.id, &s.agent, &s.cwd, &s.branch, &s.title, &s.t, &s.yolo}
}

type hit struct {
	row  int64
	tier int
	t    int64
}

func hits(db *sql.DB, query string, args ...any) (out []hit, err error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var h hit
		if err := rows.Scan(&h.row, &h.tier, &h.t); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

var likeEscape = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// 第一路：所有词都字面命中。标题、路径、分支命中的在前，然后是你说过的话、agent 的回复，同档按最近活动
func exact(db *sql.DB, q string, limit int) ([]hit, error) {
	var likes []any
	terms := strings.Fields(q)
	slices.SortStableFunc(terms, func(a, b string) int { return len(b) - len(a) }) // 长词少见，先比它能最快排除不相干的会话
	for _, t := range terms {
		likes = append(likes, "%"+likeEscape.Replace(t)+"%")
	}
	// 每个词都要在其中一列出现
	all := func(columns ...string) string {
		var and []string
		for i := range likes {
			var or []string
			for _, c := range columns {
				or = append(or, fmt.Sprintf(`%s LIKE ?%d ESCAPE '\'`, c, i+1))
			}
			and = append(and, "("+strings.Join(or, " OR ")+")")
		}
		if and == nil {
			return "1"
		}
		return strings.Join(and, " AND ")
	}
	// 要把所有正文扫一遍，是搜索里最慢的一步，所以分给几个连接同时扫
	n := max(1, runtime.NumCPU()/2)
	if likes == nil {
		n = 1 // 没有关键词就不用看正文
	}
	parts, errs := make([][]hit, n), make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			parts[i], errs[i] = hits(db, fmt.Sprintf(`SELECT rowid, CASE WHEN %s THEN 0 WHEN %s THEN 1 ELSE 2 END tier, t
				FROM s WHERE hidden=0 AND rowid%%%d=%d AND %s ORDER BY tier, t DESC LIMIT %d`,
				all("head"), all("head", "prompts"), n, i, all("head", "prompts", "replies"), limit), likes...)
		})
	}
	wg.Wait()
	merged := slices.Concat(parts...)
	slices.SortFunc(merged, func(a, b hit) int {
		return cmp.Or(cmp.Compare(a.tier, b.tier), cmp.Compare(b.t, a.t), cmp.Compare(a.row, b.row))
	})
	return merged[:min(len(merged), limit)], errors.Join(errs...)
}

var (
	word     = regexp.MustCompile(`[\p{L}\p{N}]+`)
	asciiEnd = regexp.MustCompile(`^\w{2,}$`)
)

// 中文是相邻两字，其余是整词
func words(q string) []string { return word.FindAllString(tokenize(strings.ToLower(q)), -1) }

// 第二路：允许只命中部分词，按最相关的那一段打分（BM25），越罕见的词分量越重
func fuzzy(db *sql.DB, q string, limit int) ([]hit, error) {
	ws := words(q)
	if len(ws) == 0 {
		return nil, nil
	}
	prefix := asciiEnd.MatchString(ws[len(ws)-1]) // 最后一个词可能还没打完
	var total int
	if err := db.QueryRow("SELECT count(*) FROM f").Scan(&total); err != nil {
		return nil, err
	}
	var terms []string
	for i, w := range ws {
		if i == len(ws)-1 && prefix {
			terms = append(terms, `"`+w+`"*`)
			continue
		}
		// 一半以上的段落都有的词（a、the）在 BM25 里得分为 0，却最费时间
		var in int
		if err := db.QueryRow("SELECT doc FROM v WHERE term=?", w).Scan(&in); err != nil && err != sql.ErrNoRows {
			return nil, err
		}
		if in*2 <= total {
			terms = append(terms, `"`+w+`"`)
		}
	}
	if terms == nil {
		return nil, nil // 剩下的都交给字面匹配
	}
	return hits(db, fmt.Sprintf(`WITH h AS MATERIALIZED (SELECT rowid/10000 r, bm25(f, 2, 1.5, 1) score FROM f WHERE f MATCH ?)
		SELECT r, 0, 0 FROM h GROUP BY r ORDER BY min(score) LIMIT %d`, limit), strings.Join(terms, " OR "))
}

// 合并两路。多个词：标题路径全中的在前，其余按相关度；单个词没有相关度可比，按最近活动
func rank(db *sql.DB, q string, limit int) ([]int64, error) {
	var a, b []hit
	var errA, errB error
	var wg sync.WaitGroup
	wg.Go(func() { a, errA = exact(db, q, limit) })
	wg.Go(func() { b, errB = fuzzy(db, q, limit) })
	wg.Wait()
	if err := errors.Join(errA, errB); err != nil {
		return nil, err
	}
	merged := append(append([]hit{}, a...), b...)
	if len(strings.Fields(q)) > 1 {
		top := 0
		for top < len(a) && a[top].tier == 0 {
			top++
		}
		merged = append(append(append([]hit{}, a[:top]...), b...), a[top:]...)
	}
	var out []int64
	seen := map[int64]bool{}
	for _, h := range merged {
		if !seen[h.row] {
			seen[h.row] = true
			out = append(out, h.row)
		}
	}
	return out, nil
}

func search(db *sql.DB, q string, limit int) ([]*session, error) {
	ids, err := rank(db, q, limit*2)
	if err != nil {
		return nil, err
	}
	get, err := db.Prepare("SELECT " + cols + " FROM s WHERE rowid=?")
	if err != nil {
		return nil, err
	}
	defer get.Close()
	var all, out []*session
	here := map[string]bool{}
	for _, r := range ids {
		s := &session{}
		if err := get.QueryRow(r).Scan(s.fields()...); err == sql.ErrNoRows { // 另一个 resume 刚更新过索引
			continue
		} else if err != nil {
			return nil, err
		}
		all = append(all, s)
		if !s.archived() {
			here[s.id] = true
		}
	}
	// 归档里拷回本地的会话有两份，本地优先
	seen := map[string]bool{}
	for _, s := range all {
		if seen[s.id] || (s.archived() && here[s.id]) {
			continue
		}
		seen[s.id] = true
		out = append(out, s)
	}
	return out[:min(len(out), limit)], nil
}

func byID(db *sql.DB, prefix string) (*session, error) {
	rows, err := db.Query("SELECT "+cols+",prompts,replies FROM s WHERE id LIKE ? ESCAPE '\\' AND id<>'' ORDER BY id=? DESC, substr(file,1,?)=?, t DESC",
		likeEscape.Replace(prefix)+"%", prefix, len([]rune(archive)), archive)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var found *session
	for rows.Next() {
		s := &session{}
		if err := rows.Scan(append(s.fields(), &s.prompts, &s.replies)...); err != nil {
			return nil, err
		}
		if found == nil {
			found = s
		} else if found.id != s.id && found.id != prefix {
			return nil, fmt.Errorf("%s 对应多个会话，请多写几位", prefix)
		}
	}
	if found == nil {
		return nil, fmt.Errorf("没有这个会话：%s", prefix)
	}
	return found, rows.Err()
}
