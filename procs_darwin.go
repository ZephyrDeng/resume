package main

import (
	"bytes"
	"fmt"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// 不开 ps、lsof：两个加起来要几十毫秒，直接问内核约一毫秒
var system = processes{
	all: func() (out []proc) {
		list, _ := unix.SysctlKinfoProcSlice("kern.proc.all")
		for _, k := range list {
			p := proc{pid: int(k.Proc.P_pid), ppid: int(k.Eproc.Ppid), name: unix.ByteSliceToString(k.Proc.P_comm[:]), started: time.Unix(k.Proc.P_starttime.Unix())}
			if dev := uint32(k.Eproc.Tdev); dev>>24 == 16 { // 16 是伪终端的主设备号
				p.tty = fmt.Sprintf("/dev/ttys%03d", dev&0xffffff)
			}
			out = append(out, p)
		}
		return
	},
	// 依次是：参数个数、程序路径、补齐用的 0、各个参数、环境变量
	args: func(pid int) (out []string) {
		b, err := unix.SysctlRaw("kern.procargs2", pid)
		if err != nil || len(b) < 4 {
			return nil
		}
		n := int(le.Uint32(b))
		_, b, _ = bytes.Cut(b[4:], []byte{0})
		b = bytes.TrimLeft(b, "\x00")
		for ; n > 0 && len(b) > 0; n-- {
			var arg []byte
			arg, b, _ = bytes.Cut(b, []byte{0})
			out = append(out, string(arg))
		}
		return
	},
	cwd: func(pid int) string { // PROC_PIDVNODEPATHINFO；开头 152 字节是文件信息
		var buf [2352]byte
		if procInfo(2, pid, 9, 0, buf[:]) < 152 {
			return ""
		}
		return unix.ByteSliceToString(buf[152:1176])
	},
	files: func(pid int) (out []string) {
		fds := make([]byte, 8*4096)
		for fds = fds[:procInfo(2, pid, 1, 0, fds)]; len(fds) >= 8; fds = fds[8:] {
			if le.Uint32(fds[4:]) != 1 { // 只要普通文件，跳过 socket、管道
				continue
			}
			var buf [1200]byte
			if procInfo(3, pid, 2, uintptr(le.Uint32(fds)), buf[:]) == len(buf) {
				out = append(out, unix.ByteSliceToString(buf[176:]))
			}
		}
		return
	},
}

// 就是 libproc 的 proc_pidinfo（call=2）和 proc_pidfdinfo（call=3），返回写入的字节数
func procInfo(call, pid, flavor int, arg uintptr, buf []byte) int {
	n, _, e := syscall.Syscall6(336, uintptr(call), uintptr(pid), uintptr(flavor), arg, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if e != 0 {
		return 0
	}
	return int(n)
}
