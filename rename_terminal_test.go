package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestAdapterOwnership(t *testing.T) {
	for app, procName := range map[string]string{"tmux": "tmux: server", "kitty": "kitty", "wezterm": "wezterm-gui", "iterm2": "iTerm2", "terminal": "Terminal", "ghostty": "ghostty"} {
		t.Run(app, func(t *testing.T) {
			dir := t.TempDir()
			fakeSystem(t, fake{proc: p(40, 1, "", procName)}, fake{proc: p(41, 40, "/dev/ttys001", "zsh"), cwd: dir + "/demo"})
			dir = home
			system.cwd = func(int) string { return dir + "/demo" }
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
