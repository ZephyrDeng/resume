package main

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func Test记住目录里的文件名(t *testing.T) {
	home = t.TempDir()
	d, cache := t.TempDir(), cacheDir()
	os.MkdirAll(cache, 0o700)
	write := func(name, s string) { os.WriteFile(d+"/"+name, []byte(s), 0o600) }
	list := func() string {
		loadDirs()
		var out []string
		for _, e := range readDir(d) {
			if out = append(out, e.name); e.dir {
				out[len(out)-1] += "/"
			} else {
				out[len(out)-1] += strings.Repeat("+", int(e.size))
			}
		}
		saveDirs()
		slices.Sort(out)
		return strings.Join(out, " ")
	}
	expect := func(want string) {
		t.Helper()
		if got := list(); got != want {
			t.Fatalf("得到 %q，应为 %q", got, want)
		}
	}
	old := func() { long := time.Now().Add(-time.Hour); os.Chtimes(d, long, long) }
	write("甲 a", "1")
	os.Mkdir(d+"/sub", 0o700)
	os.WriteFile(d+"/sub/x", []byte("123"), 0o600)
	os.Symlink(d+"/sub", d+"/link")
	os.Symlink(d+"/none", d+"/broken")
	expect("link/ sub/ 甲 a+") // 目录刚改过，不记
	if len(dirs.now) != 0 {
		t.Fatal("刚改过的目录不该记住")
	}
	old()
	expect("link/ sub/ 甲 a+")
	if len(dirs.now) != 1 {
		t.Fatal("没有记住")
	}
	write("甲 a", "12") // 只改内容，目录的时间不变
	expect("link/ sub/ 甲 a++")
	if len(dirs.old) != 1 || dirs.changed && len(dirs.old) == 0 {
		t.Fatal("没有用上记住的名字")
	}
	write("b", "") // 新文件会改目录的时间
	expect("b link/ sub/ 甲 a++")
	os.Remove(d + "/b")
	old()
	os.Chtimes(d, time.Now().Add(-time.Minute), time.Now().Add(-time.Minute))
	expect("link/ sub/ 甲 a++")
	os.WriteFile(cache+"dirs", []byte("x\x00999\x00999999\x00"), 0o600) // 坏文件
	expect("link/ sub/ 甲 a++")
	if len(readDir(d+"/none")) != 0 {
		t.Fatal("不存在的目录")
	}
}
