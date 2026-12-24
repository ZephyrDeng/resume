package main

import (
	"hash/fnv"
	"os"
	"strings"
)

var home = os.Getenv("HOME")

// 一种 agent：会话存在哪、怎么读、怎么恢复。加一种 agent 就是在 agents 里加一项
type agent struct {
	name  string
	color uint8         // 界面里的颜色，终端 256 色编号
	list  func() []unit // 本机所有会话，只看目录和文件时间，不读内容；没装这个 agent 就返回空
	// 一个文件（数据库）里有很多会话时才有：list 给出整个数据库，它变了再用 expand 列出里面每个会话
	expand  func(file string) ([]unit, error)
	parse   func(file string) (*parsed, error)
	command func(s *session) []string // 恢复会话的命令，在 s.cwd 里执行
}

// 一个会话在磁盘上的位置。stamp 变了就重新解析
type unit struct {
	agent, file string // expand 列出来的写成 数据库路径#会话 id
	stamp       uint64
}

type session struct {
	near                                []spelling
	evidence                            string
	probability                         *float64
	calls, toolMatch                    string
	file, id, agent, cwd, branch, title string
	t                                   int64
	yolo                                bool
	prompts, replies                    string // 各自用空行隔开
	turns                               []byte // 发言顺序：每条是「长度<<1 | 是不是你说的」，变长整数
}

type entry struct {
	name        string
	dir         bool
	mtime, size int64 // 纳秒；字节
}

// 由修改时间、大小这些数字算出，任何一个变了都会变；不会是 0
func stampOf(parts ...int64) uint64 {
	h := fnv.New64a()
	for _, p := range parts {
		var b [8]byte
		le.PutUint64(b[:], uint64(p))
		h.Write(b[:])
	}
	return h.Sum64() | 1
}

// 会话由几个文件组成时，任何一个变了都要重读。第一个文件必须存在，其余可以没有
func unitOf(agent, file string, also ...string) (unit, bool) {
	var parts []int64
	for i, f := range append([]string{file}, also...) {
		st, err := os.Stat(f)
		if err != nil {
			if i == 0 {
				return unit{}, false
			}
			parts = append(parts, 0, 0)
			continue
		}
		parts = append(parts, st.ModTime().UnixNano(), st.Size())
	}
	return unit{agent, file, stampOf(parts...)}, true
}

func isJSONL(name string) bool {
	return (strings.HasSuffix(name, ".jsonl") || strings.HasSuffix(name, ".jsonl.zst")) && !strings.HasPrefix(name, "._")
}
