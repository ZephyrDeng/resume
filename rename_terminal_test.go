package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestAdapterOwnership(t *testing.T) {
	for app, procName := range map[string]string{"tmux": "tmux: server", "kitty": "kitty", "wezterm": "wezterm-gui", "iterm2": "iTerm2", "terminal": "Terminal", "ghostty": "ghostty"} {
		t.Run(app, func(t *testing.T) {
			procs := []fake{{proc: p(40, 1, "", procName)}, {proc: p(41, 40, "/dev/ttys001", "zsh")}}
			if app == "ghostty" || app == "terminal" || app == "iterm2" { // macOS 上隔着一层 root 的 login
				procs = append(procs, fake{proc: p(42, 40, "/dev/ttys001", "login")}, fake{proc: p(43, 41, "/dev/ttys001", "claude")})
				procs[1].ppid = 42
			}
			fakeSystem(t, procs...)
			dir := home
			system.cwd = func(pid int) string {
				if pid == 42 {
					return ""
				}
				return dir + "/demo"
			}
			put(t, "demo/.git/HEAD", "ref: refs/heads/main")
			save := command
			t.Cleanup(func() { command = save })
			title := ""
			writes := 0
			command = func(bin string, args ...string) (string, error) {
				auto := title == ""
				if args[len(args)-1] == "demo terminal" {
					writes++
					title = "demo terminal"
					return "", nil
				}
				switch app {
				case "tmux":
					return fmt.Sprintf("@1\t%%1\t41\t%d\t%s", map[bool]int{true: 1}[auto], first(title, "zsh")), nil
				case "kitty":
					return fmt.Sprintf(`[{"tabs":[{"id":1,"title":%q,"title_overridden":%t,"windows":[{"id":4,"pid":41}]}]}]`, title, !auto), nil
				case "wezterm":
					return fmt.Sprintf(`[{"tab_id":1,"pane_id":4,"tab_title":%q,"tty_name":"/dev/ttys001"}]`, title), nil
				case "iterm2":
					return fmt.Sprintf(`[{"ID":"t","Pane":"s","Title":%q,"Auto":%t,"TTY":"/dev/ttys001"}]`, title, auto), nil
				default:
					if !strings.Contains(args[1], "title of t") && !strings.Contains(args[1], "name override") {
						t.Fatal("missing override")
					}
					return "uid\t/dev/ttys001\t" + title + "\t.", nil
				}
			}
			o := organizer{mode: "apply"}
			if app == "tmux" {
				if err := o.tabRound(app, false); err != nil || writes != 0 {
					t.Fatal(err)
				}
			}
			if err := o.tabRound(app, true); err != nil || writes != 1 || o.log.renamed != 1 {
				t.Fatal(err, o.log)
			}
			title = "custom"
			if err := o.tabRound(app, true); err != nil || writes != 1 || o.log.skipped != 1 {
				t.Fatal(err, o.log)
			}
		})
	}
}

func TestTabOutsideProject(t *testing.T) {
	fakeSystem(t, fake{proc: p(40, 1, "", "ghostty")}, fake{proc: p(41, 40, "/dev/ttys001", "login")}, fake{proc: p(42, 41, "/dev/ttys001", "zsh"), cwd: "/"})
	fakeCommand(t, map[string]string{"osascript": "uid\t/dev/ttys001\t\t."})
	o := organizer{}
	if err := o.tabRound("ghostty", false); err != nil || o.log.reasons["当前目录不是可整理的 Git 项目"] != 1 {
		t.Fatal(err, o.log)
	}
}

func TestRenameDefaultsToCurrentTerminal(t *testing.T) {
	fakeSystem(t)
	t.Setenv("PATH", "") // 没装 Rex
	log := fakeCommand(t, nil)
	for _, c := range []struct {
		app  string
		args []string
		rex  bool
	}{
		{"Ghostty", nil, false},
		{"Ghostty", []string{"apply", "--rename-only"}, false},
		{"tmux", nil, false},
		{"Rex", nil, true},
		{"launchd", nil, true},
		{"Ghostty", []string{"--terminal", "rex"}, true},
		{"Ghostty", []string{"--cleanup-only"}, true}, // 只有 Rex 支持
		{"Ghostty", []string{"--model", "haiku"}, true},
		{"Ghostty", []string{"new", "--name", "x"}, true},
	} {
		*log = nil
		inTerminal(t, c.app)
		err := organize(c.args)
		if usedRex := err != nil && strings.Contains(err.Error(), "rex "); usedRex != c.rex || (len(*log) == 0) != c.rex {
			t.Errorf("%s %v：%v %v", c.app, c.args, err, *log)
		}
	}
}

func TestTabProtectionAcrossSnapshots(t *testing.T) {
	for _, mode := range []string{"nested", "manual", "raced", "mismatch", "missing flag"} {
		t.Run(mode, func(t *testing.T) {
			procs := []fake{{proc: p(40, 1, "", "kitty")}, {proc: p(41, 40, "/dev/pts/3", "zsh")}}
			if mode == "nested" {
				procs = append(procs, fake{proc: p(42, 41, "/dev/pts/3", "tmux: client")})
			}
			fakeSystem(t, procs...)
			system.cwd = func(int) string { return home + "/demo" }
			put(t, "demo/.git/HEAD", "ref: refs/heads/main")
			saved := command
			t.Cleanup(func() { command = saved })
			writes, reads := 0, 0
			command = func(bin string, args ...string) (string, error) {
				if bin != "kitten" {
					t.Fatal(bin)
				}
				if args[1] == "set-tab-title" {
					writes++
					return "", nil
				}
				reads++
				overridden := "false"
				if mode == "manual" || mode == "raced" && reads > 1 {
					overridden = "true"
				}
				if mode == "missing flag" {
					overridden = "null"
				}
				return fmt.Sprintf(`[{"tabs":[{"id":9,"title":"my shell","title_overridden":%s,"windows":[{"id":3,"pid":41}]}]}]`, overridden), nil
			}
			o := organizer{mode: "apply"}
			err := o.tabRound("kitty", false)
			if mode == "mismatch" {
				if err == nil || writes != 1 || o.log.unknown != 1 || len(o.state) != 0 {
					t.Fatal(writes, err, o.log)
				}
			} else if err != nil || writes != 0 || o.log.skipped != 1 {
				t.Fatal(writes, err, o.log)
			}
		})
	}
}
