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
		fmt.Printf("skip %q [%s]\n", id, why)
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
	fmt.Printf("%s %s %s %q → %q\n", status, kind, id, from, to)
}
func (r *report) summary(mode string, err error) {
	n := r.moved + r.renamed + r.cleaned
	if mode == "watch" && n+r.unknown == 0 && err == nil && !r.verbose {
		return
	}
	state := first(mode, "preview")
	if err != nil {
		if n > 0 {
			state += " partial"
		} else {
			state += " interrupted"
		}
	}
	if n+r.planned == 0 && r.unknown == 0 && err == nil {
		if r.skipped == 0 {
			fmt.Println("no sessions found")
		} else {
			fmt.Println("no changes")
		}
	}
	for _, reason := range slices.Sorted(maps.Keys(r.reasons)) {
		fmt.Printf("skip %d × %s\n", r.reasons[reason], reason)
	}
	fmt.Printf("%s planned=%d renamed=%d moved=%d cleaned=%d skipped=%d unconfirmed=%d\n", state, r.planned, r.renamed, r.moved, r.cleaned, r.skipped, r.unknown)
}
func (o *organizer) explain(plan []change) {
	for _, c := range plan {
		if !c.eligible {
			o.log.skip(c.ID, c.reason)
			continue
		}
		if c.dest == "" && c.Label == c.name {
			o.log.skip(c.ID, "already normalized")
		}
		if c.dest == "" && c.Label != c.name && o.mode == "" {
			o.log.change("plan", "rename", c.ID, c.Label, c.name)
		}
		for i, w := range c.windows {
			old := c.Windows[i]
			if old.Label == w.Label {
				reason := "already normalized"
				if !o.auto(old, c.rexSession) {
					reason = "manual window label"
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
