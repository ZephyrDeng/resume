package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Every adapter describes the whole tab, including non-focused splits.
// An absent title override flag is not evidence of an automatic title.
type tabPane struct {
	ID, Pane, TTY string
	PID           int
	Title         *string
	Auto          *bool
}
type tabTarget struct {
	id, title, binding, want, skip string
	automatic                      bool
}

func terminalPanes(app string) ([]tabPane, error) {
	var panes []tabPane
	switch app {
	case "tmux":
		out, err := command("tmux", "list-panes", "-a", "-F", "#{window_id}\t#{pane_id}\t#{pane_pid}\t#{automatic-rename}\t#{window_name}")
		if err != nil {
			return nil, err
		}
		for l := range strings.Lines(out) {
			f := strings.Split(strings.TrimSuffix(l, "\n"), "\t")
			if len(f) != 5 || !strings.HasPrefix(f[0], "@") || !strings.HasPrefix(f[1], "%") {
				return nil, errors.New("invalid tmux pane")
			}
			if _, err := strconv.ParseUint(f[0][1:], 10, 64); err != nil {
				return nil, err
			}
			pid, err := strconv.Atoi(f[2])
			if err != nil || pid <= 1 {
				return nil, errors.New("missing pane pid")
			}
			auto := f[3] == "on" || f[3] == "1"
			panes = append(panes, tabPane{ID: f[0], Pane: f[1], PID: pid, Title: &f[4], Auto: &auto})
		}
	case "wezterm":
		var rows []struct {
			Tab   *int    `json:"tab_id"`
			Pane  *int    `json:"pane_id"`
			TTY   string  `json:"tty_name"`
			Title *string `json:"tab_title"`
		}
		if err := commandJSON(&rows, "wezterm", "cli", "list", "--format", "json"); err != nil {
			return nil, err
		}
		for _, r := range rows {
			if r.Tab == nil || r.Pane == nil {
				return nil, errors.New("missing WezTerm tab or pane id")
			}
			auto := r.Title != nil && *r.Title == ""
			panes = append(panes, tabPane{ID: strconv.Itoa(*r.Tab), Pane: strconv.Itoa(*r.Pane), TTY: r.TTY, Title: r.Title, Auto: &auto})
		}
	case "kitty":
		var ls []struct {
			Tabs []struct {
				ID       int
				Title    *string
				Override *bool `json:"title_overridden"`
				Windows  []struct{ ID, PID int }
			}
		}
		if err := commandJSON(&ls, "kitten", "@", "ls"); err != nil {
			return nil, fmt.Errorf("kitty remote control must already be authorized: %w", err)
		}
		for _, win := range ls {
			for _, t := range win.Tabs {
				if t.ID <= 0 || len(t.Windows) == 0 {
					return nil, errors.New("missing kitty tab/windows")
				}
				var auto *bool
				if t.Override != nil {
					v := !*t.Override
					auto = &v
				}
				for _, w := range t.Windows {
					if w.ID <= 0 || w.PID <= 1 {
						return nil, errors.New("missing kitty window/pid")
					}
					panes = append(panes, tabPane{ID: strconv.Itoa(t.ID), Pane: strconv.Itoa(w.ID), PID: w.PID, Title: t.Title, Auto: auto})
				}
			}
		}
	case "ghostty", "terminal", "iterm2":
		raw, err := macTabs(app, "", "", "")
		if err != nil {
			return nil, err
		}
		if app == "iterm2" {
			err = json.Unmarshal([]byte(raw), &panes)
			return panes, err
		}
		for line := range strings.Lines(raw) {
			fields := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
			if len(fields) != 4 || fields[3] != "." {
				return nil, errors.New("ambiguous macOS title")
			}
			auto := fields[2] == ""
			panes = append(panes, tabPane{ID: fields[0], Pane: fields[1], TTY: fields[1], Title: &fields[2], Auto: &auto})
		}
	default:
		return nil, errors.New("expected rex, tmux, wezterm, kitty, ghostty, iterm2 or terminal")
	}
	return panes, nil
}

func setTab(app string, t tabTarget) error {
	var err error
	switch app {
	case "tmux":
		_, err = command("tmux", "rename-window", "-t", t.id, t.want)
	case "wezterm":
		_, err = command("wezterm", "cli", "set-tab-title", "--tab-id", t.id, t.want)
	case "kitty":
		_, err = command("kitten", "@", "set-tab-title", "--match", "id:"+t.id, t.want)
	default:
		_, err = macTabs(app, t.id, t.title, t.want)
	}
	return err
}

func (o *organizer) tabs(app string) (map[string]tabTarget, error) {
	panes, err := terminalPanes(app)
	if err != nil {
		return nil, err
	}
	out := map[string]tabTarget{}
	ps := byPid(system.all())
	for _, p := range panes {
		if !validLabel(p.ID) || !validLabel(p.Pane) {
			return nil, errors.New("missing stable id")
		}
		t := out[p.ID]
		t.id = p.ID
		if p.Auto == nil || p.Title == nil {
			t.skip = "unknown title ownership"
		} else {
			if t.binding != "" && (t.title != *p.Title || t.automatic != *p.Auto) {
				t.skip = "inconsistent split titles"
			}
			t.title = *p.Title
			t.automatic = *p.Auto
		}
		if p.PID > 1 {
			p.TTY = ps[p.PID].tty
		}
		found := false
		if p.TTY != "" {
			ids := []int{}
			for pid, pr := range ps {
				if pr.tty != p.TTY {
					continue
				}
				if strings.HasPrefix(pr.name, "tmux") {
					t.skip = "nested tmux"
					break
				}
				if p.PID > 1 && pid != p.PID {
					continue
				}
				// For TTY-only protocols verify that the process belongs to this app.
				if strings.ToLower(appOf(ps, pid)) != app {
					continue
				}
				if p.PID == 0 && ps[pr.ppid].tty == pr.tty {
					continue
				}
				ids = append(ids, pid)
			}
			if len(ids) == 1 {
				pid := ids[0]
				repo := o.project(system.cwd(pid))
				if repo.name != "" {
					found = true
					if t.want != "" && !strings.HasPrefix(t.binding, repo.key+"\n") {
						t.skip = "mixed project"
					}
					if t.binding == "" {
						t.binding = repo.key + "\n"
					}
					t.binding += fmt.Sprintf("%s/%d/%d;", p.Pane, pid, ps[pid].started.UnixNano())
					t.want = o.terminal(repo.name)
				}
			}
		}
		if !found && t.skip == "" {
			t.skip = "unknown local process or project"
		}
		out[p.ID] = t
	}
	return out, nil
}
func (o *organizer) tabRound(app string, allowTmux bool) (err error) {
	o.log = report{verbose: o.log.verbose}
	defer func() { o.log.summary(o.mode, err) }()
	return o.locked(func() error {
		initial, e := o.tabs(app)
		if e != nil {
			return e
		}
		for _, id := range slices.Sorted(maps.Keys(initial)) {
			t := initial[id]
			k := app + ":" + digest(t.binding+id)
			switch {
			case t.skip != "":
				o.log.skip(id, t.skip)
				continue
			case !validLabel(t.want):
				o.log.skip(id, "invalid target label")
				continue
			case !t.automatic && o.state[k] != digest(t.title):
				o.log.skip(id, "manual title")
				continue
			case t.title == t.want:
				o.log.skip(id, "already normalized")
				continue
			case app == "tmux" && t.automatic && !allowTmux:
				o.log.skip(id, "--take-over-tmux required (disables automatic-rename)")
				continue
			case o.mode == "":
				o.log.change("plan", "rename", id, t.title, t.want)
				continue
			}
			now, e := o.tabs(app)
			if e != nil {
				return e
			}
			if now[id] != t {
				o.log.skip(id, "target changed")
				continue
			}
			writeErr := setTab(app, t)
			after, readErr := o.tabs(app)
			a := after[id]
			if writeErr != nil || readErr != nil || a.binding != t.binding || a.skip != "" || a.title != t.want || a.automatic {
				o.log.change("unconfirmed", "rename", id, t.title, t.want)
				return errors.Join(writeErr, readErr, errors.New("terminal rename could not be verified"))
			}
			o.log.change("confirmed", "rename", id, t.title, t.want)
			o.state[k] = digest(t.want)
		}
		return nil
	})
}
func (o *organizer) terminalLoop(app string, takeOver bool, interval int) error {
	for {
		if err := o.tabRound(app, takeOver); err != nil || o.mode != "watch" {
			return err
		}
		select {
		case <-o.ctx.Done():
			return nil
		case <-time.After(time.Duration(interval) * time.Second):
		}
	}
}
