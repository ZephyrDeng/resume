package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

type jsonOptions struct {
	subagents                bool
	role                     string
	tools, show              bool
	window                   int
	project                  string
	all, metadata, hasOffset bool
	limit, offset            int
	evidence                 map[sessionKey]string
}

func (o jsonOptions) custom() bool {
	return o.show || o.subagents || o.project != "" || o.all || o.metadata || o.limit > 0
}

// --json 的一条结果，字段名是对外约定
type metadata struct {
	Subagent        bool   `json:"subagent,omitempty"`
	ProjectEvidence string `json:"project_evidence,omitempty"`
	Kind            string `json:"kind"` // session，或没有会话的 worktree
	ID              string `json:"id"`
	Agent           string `json:"agent"`
	State           string `json:"state"`
	Time            string `json:"time"`
	Cwd             string `json:"cwd"`
	Branch          string `json:"branch"`
	File            string `json:"file"`
}
type item struct {
	metadata
	Title    string   `json:"title"`
	Excerpts []string `json:"excerpts"`
}

// 只提取 --json 专用选项，保留 -- 之后的字面关键词。
func (o *jsonOptions) parse(args []string) ([]string, error) {
	end := slices.Index(args, "--")
	if end < 0 {
		end = len(args)
	}
	if !slices.Contains(args[:end], "--json") {
		return args, nil
	}
	o.show = slices.Contains(args[:end], "--show")
	var rest []string
	for i := 0; i < end; i++ {
		a := args[i]
		switch a {
		case "--show":
			continue
		case "--include-tools":
			o.tools = true
		case "--include-subagents":
			o.subagents = true
		case "--all":
			o.all = true
		case "--metadata-only":
			o.metadata = true
		case "--role", "--context", "--limit", "--offset":
			i++
			if i == end {
				return nil, fmt.Errorf("%s 缺少参数", a)
			}
			if a == "--role" {
				o.role = args[i]
				if !slices.Contains([]string{"user", "assistant", "tool"}, o.role) {
					return nil, errors.New("--role user|assistant|tool")
				}
				continue
			}
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 0 {
				return nil, fmt.Errorf("%s 数值无效", a)
			}
			switch a {
			case "--context":
				if !o.show || n > 20 {
					return nil, errors.New("--show ID --json --context 0..20 关键词")
				}
				o.window = n
			case "--limit":
				if n == 0 {
					return nil, errors.New("--limit 需要正整数")
				}
				o.limit = n
			case "--offset":
				o.offset = n
				o.hasOffset = true
			}
		default:
			if dir, ok := strings.CutPrefix(a, "project:"); ok && !o.show {
				if dir == "" || o.project != "" {
					return nil, errors.New("需要一个 project:<path>")
				}
				o.project = dir
			} else {
				rest = append(rest, a)
			}
		}
	}
	if o.show && (o.all || o.metadata || o.limit > 0) || o.limit > 0 && o.all || o.hasOffset && o.limit == 0 {
		return nil, errors.New("使用 --json [--all | --limit N [--offset N]] [--metadata-only]")
	}
	if !o.show && (o.tools || o.role != "") {
		return nil, errors.New("--role 和 --include-tools 需要 --show ID --json")
	}
	if o.role == "tool" && !o.tools {
		return nil, errors.New("--role tool 需要 --include-tools")
	}
	return append(rest, args[end:]...), nil
}

// 完整枚举只在刷新后的索引上执行一次，避免把上次的结果和全量输出同时留在内存中。
func (o jsonOptions) run(x *index, words []string) error {
	now, err := x.refresh(nil)
	if err != nil {
		return err
	}
	if o.subagents {
		now, err = now.withSubagents()
		if err != nil {
			return err
		}
	}
	if o.show {
		return o.inspect(now, words)
	}
	q := parseQuery(strings.Join(words, " "), time.Now())
	if o.project != "" {
		if err := o.scope(&q); err != nil {
			return err
		}
	}
	limit := jevCandidates
	if o.all || o.limit > 0 {
		limit = 1
		for _, s := range now.segs {
			limit += s.sessions
		}
	}
	live := make(chan map[string]running, 1)
	go func() { live <- liveSessions(now.newest) }()
	noted := make(chan error, 1)
	go func() { noted <- findTrees(now).note() }()
	found := now.searchMode(q, limit, false)
	if err := <-noted; err != nil {
		return err
	}
	return list(found, q.text, <-live, true, o)
}

func (opts jsonOptions) write(found []*session, q string, live map[string]running) error {
	total := len(found)
	if opts.limit > 0 {
		found = found[min(opts.offset, total):]
		found = found[:min(len(found), opts.limit)]
	} else if !opts.all {
		found = found[:min(total, 20)]
	}

	var items []item
	var meta []metadata
	if opts.metadata {
		meta = make([]metadata, 0, len(found))
	} else {
		items = make([]item, 0, len(found))
	}
	states := map[string]string{}
	for _, s := range found {
		kind, file := "session", s.file
		if s.agent == "shell" {
			kind, file = "worktree", ""
		}
		status := states[s.cwd]
		if _, running := live[s.id]; running || s.archived() {
			status = state(s, live)
		} else if status == "" {
			status = state(s, live)
			states[s.cwd] = status
		}
		evidence := opts.evidence[sessionKey{s.agent, s.id}]
		if evidence != "" && status == "dir_deleted" {
			evidence = "recorded_session"
		}
		m := metadata{s.subagent, evidence, kind, s.id, s.agent, status, time.UnixMilli(s.t).Format(time.RFC3339), s.cwd, s.branch, file}
		if opts.metadata {
			meta = append(meta, m)
		} else {
			items = append(items, item{m, s.title, append([]string{}, excerpts(s, q, 2)...)})
		}
	}
	var rows any = items
	if opts.metadata {
		rows = meta
	}
	if opts.limit > 0 {
		rows = obj{"total": total, "items": rows}
	}
	out := json.NewEncoder(os.Stdout)
	out.SetEscapeHTML(false)
	return out.Encode(rows)
}
