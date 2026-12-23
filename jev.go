package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// 让 Jev 在本地排出的前 40 条里判断哪条最像要找的会话。
// 每次发出 40 段脱敏后的会话摘录，约 9000 token；失败时调用方沿用本地排序。

var (
	jevURL   = strings.TrimRight(os.Getenv("RESUME_JEV_URL"), "/") // 不设就不联网，对话内容不出本机
	jevKey   = os.Getenv("RESUME_JEV_KEY")
	jevModel = envOr("RESUME_JEV_MODEL", "jev-latest")
	jevDelay = envOr("RESUME_JEV_DELAY", "300ms") // 选择器里停顿多久自动重排；manual 表示只在按 Ctrl-R 时
)

const (
	jevCandidates = 40
	jevContext    = "A developer is trying to find one of their own past AI coding-agent sessions. `query` is what they remember: a few keywords, possibly inexact or using different words than the session did. Each candidate shows the title, project folder, date, how the session began (`first`), and the passage that best matches the keywords (`hit`)."
	jevQuestion   = "Which candidate session is the one the developer is looking for? Judge by what the session was mainly about; a passing mention of the keywords is weak evidence."
)

type obj = map[string]any

// 单个词分不出主次，只有多个词才值得自动调用
func jevWorthwhile(q string) bool { return jevURL != "" && len(strings.Fields(q)) > 1 }

func rerank(db *sql.DB, q string, list []*session) error {
	top := list[:min(len(list), jevCandidates)]
	if len(top) < 2 {
		return nil
	}
	criteria := obj{}
	for i, s := range top {
		if err := s.load(db); err != nil {
			return err
		}
		criteria[fmt.Sprintf("s%d", i)] = obj{
			"title": redact(s.title, 0, len(s.title)), "project": place(s.cwd), "date": time.UnixMilli(s.t).Format(time.DateOnly),
			"first": cut(redact(s.prompts, 0, step(s.prompts, 0, 400)), 140), "hit": bestPassage(s.prompts+"\n"+s.replies, slices.Collect(tokens(strings.ToLower(q)))),
		}
		s.prompts, s.replies = "", ""
	}
	body, err := json.Marshal(obj{"model": jevModel, "state": obj{"query": redact(q, 0, len(q))}, "questions": obj{"pick": obj{
		"type": "choice", "instructions": obj{"context": jevContext, "question": jevQuestion}, "criteria": criteria}}})
	if err != nil {
		return err
	}
	req, err := http.NewRequest("POST", jevURL+"/v1/systemone", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if jevKey != "" {
		req.Header.Set("Authorization", "Bearer "+jevKey)
	}
	res, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return errors.Unwrap(err) // 去掉外层的网址，只留原因
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	var out struct {
		Answers struct {
			Pick struct{ Probabilities map[string]float64 }
		}
		Error struct{ Message string }
	}
	if err := json.Unmarshal(raw, &out); res.StatusCode != 200 || err != nil || len(out.Answers.Pick.Probabilities) == 0 {
		return fmt.Errorf("%d %s", res.StatusCode, cut(oneLine(first(out.Error.Message, string(raw))), 160))
	}
	p := map[*session]float64{}
	for i, s := range top {
		p[s] = out.Answers.Pick.Probabilities[fmt.Sprintf("s%d", i)]
	}
	sort.SliceStable(top, func(i, j int) bool { return p[top[i]] > p[top[j]] })
	return nil
}

// 约 200 字的一段，在它的 160 字节内出现的不同词最多
func bestPassage(text string, words []string) string {
	low := lower(text)
	type at struct{ pos, word int }
	var found []at
	for w, t := range words {
		for from, n := 0, 0; n < 40; n++ {
			i := strings.Index(low[from:], t)
			if i < 0 {
				break
			}
			found = append(found, at{from + i, w})
			from += i + len(t)
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].pos < found[j].pos })
	best, most := 0, 0
	for i, f := range found {
		distinct := map[int]bool{}
		for _, g := range found[i:] {
			if g.pos >= f.pos+160 {
				break
			}
			distinct[g.word] = true
		}
		if len(distinct) > most {
			best, most = f.pos, len(distinct)
		}
	}
	if most == 0 {
		return ""
	}
	return redact(text, step(text, best, -30), step(text, best, 170))
}

// 密钥前缀、「密码: xxx」一类写法、网址里的账号密码、40 位以上的连续串
var secret = regexp.MustCompile(`\b(?:sk|pk|rk|ghp|gho|ghu|ghs|glpat|xox[abopr]|AKIA|jv_live)[-_A-Za-z0-9]{8,}` +
	"|(?i:((?:\\bbearer|\\bpasswd|\\bpassword|密码)\\s+|(?:token|secret|password|passwd|api[_-]?key|密码|密钥)[\"'`]?\\s*(?:[:=：]|是)\\s*[\"'`]?)[!-~]{6,})" +
	`|://[^\s/@:]+:[^\s/@]+@|[\w+/=.:~-]{40,}`)

// 取 t[a:b] 并抹掉密钥；多看两侧 300 字，免得正好从密钥中间切开而认不出来
func redact(t string, a, b int) string {
	lo := step(t, a, -300)
	wide := t[lo:step(t, b, 300)]
	var out strings.Builder
	pos := a
	for _, m := range secret.FindAllStringSubmatchIndex(wide, -1) {
		from, to := lo+m[0], lo+m[1]
		if m[3] >= 0 {
			from = lo + m[3] // 保留「密码:」这几个字，只抹掉值
		}
		if to <= pos || from >= b {
			continue
		}
		if from > pos {
			out.WriteString(t[pos:from])
		}
		out.WriteString("<redacted>")
		pos = to
	}
	if pos < b {
		out.WriteString(t[pos:b])
	}
	return oneLine(out.String())
}
