package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Linux 的 /proc。不加编译条件，这样在 macOS 上也能测
func procfs(root string) processes {
	file := func(pid int, name string) string {
		b, _ := os.ReadFile(fmt.Sprintf("%s/%d/%s", root, pid, name))
		return string(b)
	}
	return processes{
		all: func() (out []proc) {
			var boot int64
			b, _ := os.ReadFile(root + "/stat")
			for l := range strings.Lines(string(b)) {
				if v, ok := strings.CutPrefix(l, "btime "); ok {
					boot, _ = strconv.ParseInt(strings.TrimSpace(v), 10, 64)
				}
			}
			dir, err := os.Open(root)
			if err != nil {
				return nil
			}
			defer dir.Close()
			names, _ := dir.Readdirnames(-1)
			for _, n := range names {
				pid, err := strconv.Atoi(n)
				if err != nil {
					continue
				}
				// 「pid (名字) 状态 ppid 进程组 会话 tty …」，名字里可能有空格和括号；第 22 项是启动时间
				st := file(pid, "stat")
				open, end := strings.IndexByte(st, '('), strings.LastIndexByte(st, ')')
				f := strings.Fields(st[max(end, 0):])
				if open < 0 || len(f) < 21 {
					continue
				}
				p := proc{pid: pid, name: st[open+1 : end]}
				p.ppid, _ = strconv.Atoi(f[2])
				dev, _ := strconv.Atoi(f[5])
				major, minor := dev>>8&0xfff, dev>>12&0xfff00|dev&0xff
				switch {
				case major >= 136 && major < 144:
					p.tty = fmt.Sprintf("/dev/pts/%d", (major-136)<<20|minor)
				case major == 4 && minor < 64:
					p.tty = fmt.Sprintf("/dev/tty%d", minor)
				case major == 4 && minor <= 255:
					p.tty = fmt.Sprintf("/dev/ttyS%d", minor-64)
				}
				ticks, _ := strconv.ParseInt(f[20], 10, 64) // 每秒 100 下，Linux 对外一直是这个数
				p.started = time.UnixMilli(boot*1000 + ticks*10)
				out = append(out, p)
			}
			return
		},
		args: func(pid int) []string {
			line := strings.TrimSuffix(file(pid, "cmdline"), "\x00")
			if line == "" {
				return nil
			}
			return strings.Split(line, "\x00")
		},
		cwd: func(pid int) string {
			d, _ := os.Readlink(fmt.Sprintf("%s/%d/cwd", root, pid))
			return d
		},
		files: func(pid int) (out []string) {
			dir := fmt.Sprintf("%s/%d/fd", root, pid)
			fds, _ := os.ReadDir(dir)
			for _, fd := range fds {
				if f, err := os.Readlink(dir + "/" + fd.Name()); err == nil && f[0] == '/' {
					out = append(out, f)
				}
			}
			return
		},
	}
}
