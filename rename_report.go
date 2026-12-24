package main

import (
	"fmt"
	"maps"
	"slices"
)

type report struct {
	renamed, moved, cleaned, skipped, unknown, planned int
	reasons                                            map[string]int
	verbose                                            bool
}

func (r *report) skip(id, why string) {
	if r.reasons == nil {
		r.reasons = map[string]int{}
	}
	r.skipped++
	r.reasons[why]++
	if r.verbose {
		fmt.Printf("跳过 %q（%s）\n", id, why)
	}
}
func (r *report) change(status, kind, id, from, to string) {
	switch status {
	case "plan":
		r.planned++
	case "confirmed":
		switch kind {
		case "rename":
			r.renamed++
		case "move":
			r.moved++
		case "cleanup":
			r.cleaned++
		}
	default:
		r.unknown++
	}
	action := map[string]string{"rename": "改名", "move": "迁移", "cleanup": "清理"}[kind]
	result := map[string]string{
		"plan": "计划", "confirmed": "已确认", "unconfirmed": "未确认",
		"unconfirmed (missing ACK)":      "未确认（未收到回执）",
		"unconfirmed (read-back failed)": "未确认（读回核对失败）",
	}[status]
	fmt.Printf("%s%s %s %q → %q\n", result, action, id, from, to)
}
func (r *report) summary(mode string, err error) {
	n := r.moved + r.renamed + r.cleaned
	if mode == "watch" && n+r.unknown == 0 && err == nil && !r.verbose {
		return
	}
	state := map[string]string{"": "预览", "apply": "执行", "watch": "监听"}[mode]
	if err != nil {
		if n > 0 {
			state += "（部分完成）"
		} else {
			state += "（已中断）"
		}
	}
	if n+r.planned == 0 && r.unknown == 0 && err == nil {
		if r.skipped == 0 {
			fmt.Println("没有找到会话")
		} else {
			fmt.Println("无需更改")
		}
	}
	for _, reason := range slices.Sorted(maps.Keys(r.reasons)) {
		fmt.Printf("跳过 %d 项 · %s\n", r.reasons[reason], reason)
	}
	if mode == "" {
		fmt.Printf("%s · 计划 %d 项，跳过 %d 项\n", state, r.planned, r.skipped)
	} else {
		fmt.Printf("%s · 已改名 %d 项，已迁移 %d 项，已清理 %d 项，跳过 %d 项，未确认 %d 项\n", state, r.renamed, r.moved, r.cleaned, r.skipped, r.unknown)
	}
}
func (o *organizer) explain(plan []change) {
	for _, c := range plan {
		if !c.eligible {
			o.log.skip(c.ID, c.reason)
			continue
		}
		if c.dest == "" && c.Label == c.name {
			o.log.skip(c.ID, "名称已符合规则")
		}
		if c.dest == "" && c.Label != c.name && o.mode == "" {
			o.log.change("plan", "rename", c.ID, c.Label, c.name)
		}
		for i, w := range c.windows {
			old := c.Windows[i]
			if old.Label == w.Label {
				reason := "名称已符合规则"
				if !o.auto(old, c.rexSession) {
					reason = "手动设置的窗口名"
				}
				o.log.skip(w.ID, reason)
			} else if o.mode == "" {
				o.log.change("plan", "rename", w.ID, old.Label, w.Label)
			}
			if c.dest != "" && o.mode == "" {
				o.log.change("plan", "move", w.ID, c.ID, c.dest)
			}
		}
	}
}
