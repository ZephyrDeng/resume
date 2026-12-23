package main

import (
	"bytes"
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"slices"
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
	err := db.QueryRow("SELECT prompts, replies FROM body WHERE row=?", s.row).Scan(&s.prompts, &s.replies)
	if err == sql.ErrNoRows { // 没有会话的工作树
		return nil
	}
	return err
}

const cols = "row,file,id,agent,cwd,branch,title,t,yolo"

func (s *session) fields() []any {
	return []any{&s.row, &s.file, &s.id, &s.agent, &s.cwd, &s.branch, &s.title, &s.t, &s.yolo}
}

type hit struct {
	row   int64
	tier  int
	t     int64
	check bool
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
func exact(db *sql.DB, x *posts, q string, limit int) ([]hit, error) {
	terms := strings.Fields(lower(q))
	if len(terms) == 0 {
		return hits(db, "SELECT row, 0, t FROM s WHERE hidden=0 ORDER BY t DESC LIMIT ?", limit)
	}
	found, err := hits(db, "SELECT row, 0, t FROM s WHERE agent='shell'") // 没有会话的工作树不在倒排索引里
	if err != nil {
		return nil, err
	}
	for i := range found {
		found[i].check = true
	}
	found = append(found, x.literal(terms)...)
	order := func(a, b hit) int {
		return cmp.Or(cmp.Compare(a.tier, b.tier), cmp.Compare(b.t, a.t), cmp.Compare(a.row, b.row))
	}
	slices.SortFunc(found, order)
	var sure []hit // 核对只会让一条往后排，所以按顺序核对，前 limit 条都定下来就停
	for size := max(limit, 100); len(found) > 0 && (len(sure) < limit || order(sure[limit-1], found[0]) > 0); size *= 2 {
		some := found[:min(len(found), size)]
		found = found[len(some):]
		if err := verify(db, some, terms); err != nil {
			return nil, err
		}
		sure = append(sure, slices.DeleteFunc(some, func(h hit) bool { return h.tier == nowhere })...)
		slices.SortFunc(sure, order)
	}
	return sure[:min(len(sure), limit)], nil
}

const nowhere = 3

// 对着原文核对：每个词都在标题路径里是 0，都在标题路径或你说的话里是 1，要算上回复是 2，有词没出现是 nowhere
func verify(db *sql.DB, hits []hit, terms []string) error {
	var ids []int64
	at := map[int64]*hit{}
	for i := range hits {
		if h := &hits[i]; h.check {
			h.tier = nowhere
			at[h.row], ids = h, append(ids, h.row)
		}
	}
	parts := slices.Collect(slices.Chunk(ids, max(50, len(ids)/max(1, runtime.NumCPU()/2)+1)))
	errs := make([]error, len(parts))
	parallel(len(parts), func(i int) {
		var buf []byte
		errs[i] = eachRow(db, "SELECT row, title||char(10)||cwd||char(10)||branch||char(10)||id||char(10)||agent, prompts, replies FROM s LEFT JOIN body USING(row)", parts[i], func(rows *sql.Rows) error {
			var row int64
			var raw [3]sql.RawBytes
			if err := rows.Scan(&row, &raw[0], &raw[1], &raw[2]); err != nil {
				return err
			}
			left, h := terms, at[row]
			for tier, text := range raw {
				buf = append(buf[:0], text...)
				lowerBytes(buf)
				left = slices.DeleteFunc(slices.Clone(left), func(t string) bool { return bytes.Contains(buf, []byte(t)) })
				if len(left) == 0 {
					h.tier = tier
					return nil
				}
			}
			return nil
		})
	})
	return errors.Join(errs...)
}

// 一条语句取多行。逐行查的话，每次都要开始、结束一个事务，比读数据本身还慢
func eachRow(db *sql.DB, query string, ids []int64, use func(*sql.Rows) error) error {
	list, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := db.Query(query+" WHERE row IN (SELECT value FROM json_each(?))", string(list))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := use(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

var asciiEnd = regexp.MustCompile(`^\w{2,}$`)

// 合并两路。多个词：标题路径全中的在前，其余按相关度；单个词没有相关度可比，按最近活动
func rank(db *sql.DB, q string, limit int) ([]int64, error) {
	x, err := openPosts(db)
	if err != nil {
		return nil, err
	}
	a, err := exact(db, x, q, limit)
	if err != nil {
		return nil, err
	}
	b := x.relevant(q, limit)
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
	all, here := map[int64]*session{}, map[string]bool{}
	if err := eachRow(db, "SELECT "+cols+" FROM s", ids, func(rows *sql.Rows) error {
		s := &session{}
		if err := rows.Scan(s.fields()...); err != nil {
			return err
		}
		all[s.row] = s
		if !s.archived() {
			here[s.id] = true
		}
		return nil
	}); err != nil {
		return nil, err
	}
	// 归档里拷回本地的会话有两份，本地优先
	var out []*session
	seen := map[string]bool{}
	for _, r := range ids {
		s := all[r]
		if s == nil || seen[s.id] || (s.archived() && here[s.id]) { // nil：另一个 resume 刚更新过索引
			continue
		}
		seen[s.id] = true
		out = append(out, s)
	}
	return out[:min(len(out), limit)], nil
}

func byID(db *sql.DB, prefix string) (*session, error) {
	rows, err := db.Query("SELECT "+cols+",coalesce(prompts,''),coalesce(replies,'') FROM s LEFT JOIN body USING(row) WHERE id LIKE ? ESCAPE '\\' AND id<>'' ORDER BY id=? DESC, substr(file,1,?)=?, t DESC",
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
