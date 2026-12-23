package main

import (
	"database/sql"
	"fmt"
	"regexp"
	"strings"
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
}

func hits(db *sql.DB, query string, args ...any) (out []hit, err error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var h hit
		if err := rows.Scan(&h.row, &h.tier); err != nil {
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
	for _, t := range strings.Fields(q) {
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
	return hits(db, fmt.Sprintf(`SELECT rowid, CASE WHEN %s THEN 0 WHEN %s THEN 1 ELSE 2 END tier
		FROM s WHERE hidden=0 AND %s ORDER BY tier, t DESC LIMIT %d`,
		all("head"), all("head", "prompts"), all("head", "prompts", "replies"), limit), likes...)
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
	last := len(ws) - 1
	prefix := asciiEnd.MatchString(ws[last]) // 最后一个词可能还没打完
	for i, w := range ws {
		ws[i] = `"` + w + `"`
	}
	if prefix {
		ws[last] += "*"
	}
	return hits(db, fmt.Sprintf(`WITH h AS MATERIALIZED (SELECT rowid/10000 r, bm25(f, 2, 1.5, 1) score FROM f WHERE f MATCH ?)
		SELECT r, 0 FROM h GROUP BY r ORDER BY min(score) LIMIT %d`, limit), strings.Join(ws, " OR "))
}

// 合并两路。多个词：标题路径全中的在前，其余按相关度；单个词没有相关度可比，按最近活动
func rank(db *sql.DB, q string, limit int) ([]int64, error) {
	a, err := exact(db, q, limit)
	if err != nil {
		return nil, err
	}
	b, err := fuzzy(db, q, limit)
	if err != nil {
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
