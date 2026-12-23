package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 正在跑这个会话的 Rex pane
type pane struct{ Block, Where string }

var (
	uuid     = regexp.MustCompile(`[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}`)
	agyLock  = regexp.MustCompile(`/presence/([0-9a-f-]{36})`)
	codexCmd = regexp.MustCompile(`^codex\b`)
)

func run(bin string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, bin, args...)
	c.Env = append(os.Environ(), "LC_ALL=C")
	out, _ := c.Output()
	return string(out)
}

func rexJSON(v any, args ...string) { json.Unmarshal([]byte(run("rex", args...)), v) }

// 正在调用 resume 的那个会话。它刚写进了同样的关键词，列出来只会挡住真正要找的
func self(id string, live map[string]pane) bool {
	for _, k := range []string{"CLAUDE_CODE_SESSION_ID", "CODEX_THREAD_ID", "PI_SESSION_ID"} {
		if os.Getenv(k) == id {
			return true
		}
	}
	block := os.Getenv("REX_BLOCK")
	return block != "" && live[id].Block == block
}

// 会话 id → 正在跑它的 pane。可以和更新索引同时进行：只有认 codex 要查索引，那一步等 indexed 关闭
func liveSessions(db *sql.DB, indexed <-chan struct{}) map[string]pane {
	live := map[string]pane{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var all struct {
		Sessions []struct {
			ID    string `json:"session_id"`
			Label string
		}
	}
	rexJSON(&all, "session", "ls", "--json")
	for _, s := range all.Sessions {
		wg.Go(func() {
			var list struct {
				Blocks []struct {
					ID string `json:"block_id"`
				}
			}
			rexJSON(&list, "block", "ls", "-s", s.ID, "--json")
			for _, b := range list.Blocks {
				wg.Go(func() {
					for _, id := range running(db, indexed, s.ID, b.ID) {
						mu.Lock()
						live[id] = pane{b.ID, s.Label}
						mu.Unlock()
					}
				})
			}
		})
	}
	wg.Wait()
	return live
}

// 不带 -s 时 rex 只在当前会话里找 pane
func running(db *sql.DB, indexed <-chan struct{}, session, block string) (ids []string) {
	var resumes struct{ Records []struct{ Command []string } }
	rexJSON(&resumes, "block", "call", "-s", session, "-b", block, "program_resume_records", "{}")
	for _, r := range resumes.Records {
		for _, arg := range r.Command {
			if id := uuid.FindString(arg); id != "" {
				ids = append(ids, id)
			}
		}
	}
	if len(resumes.Records) > 0 {
		return ids
	}
	// codex、agy 不向 Rex 上报，看前台进程
	var proc struct {
		Foreground struct {
			Pid int
			Cwd string
		}
	}
	rexJSON(&proc, "block", "call", "-s", session, "-b", block, "process", "{}")
	if proc.Foreground.Pid == 0 {
		return nil
	}
	pid := strconv.Itoa(proc.Foreground.Pid)
	if m := agyLock.FindStringSubmatch(run("lsof", "-p", pid, "-Fn")); m != nil {
		return []string{m[1]}
	}
	ps := run("ps", "-o", "lstart=", "-o", "command=", "-p", pid) // 前 24 列是启动时间
	if len(ps) < 24 || !codexCmd.MatchString(strings.TrimSpace(ps[24:])) {
		return nil
	}
	if id := uuid.FindString(ps); id != "" {
		return []string{id}
	}
	started, err := time.ParseInLocation(time.ANSIC, ps[:24], time.Local)
	if err != nil {
		return nil
	}
	<-indexed
	return newestCodex(db, proc.Foreground.Cwd, started)
}

// 直接敲 codex 新开的会话，参数里没有 id：取同目录、在该进程启动之后创建的最新一个（id 前 48 位是创建时间）
// shortcut: 同一目录同时开两个 codex 时，两个 pane 会指向同一个会话；等 codex 向 Rex 上报后可删掉
func newestCodex(db *sql.DB, cwd string, since time.Time) []string {
	var id string
	db.QueryRow("SELECT id FROM s WHERE agent='codex' AND hidden=0 AND cwd=? ORDER BY id DESC LIMIT 1", cwd).Scan(&id)
	if len(id) < 13 {
		return nil
	}
	if born, err := strconv.ParseInt(id[:8]+id[9:13], 16, 64); err != nil || born < since.UnixMilli() {
		return nil
	}
	return []string{id}
}
