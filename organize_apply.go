package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"time"
)

func (o *organizer) inventory(ids []string) ([]rexSession, error) {
	full := ids == nil
	var err error
	if full {
		ids, err = o.list()
		if err != nil {
			return nil, err
		}
	}
	projects := map[string]project{}
	sessions, err := o.evidence(ids, projects)
	if err != nil {
		return nil, err
	}
	if full {
		clear(o.known)
		alive := map[string]bool{}
		for _, s := range sessions {
			alive[s.ID] = true
			for _, w := range s.Windows {
				alive[w.ID] = true
				alive["model:"+w.ID] = true
			}
		}
		for k := range o.state {
			if !alive[k] {
				delete(o.state, k)
			}
		}
	} else {
		// 事件只复查受影响的项目，目标会话也可能已经换了进程或目录。
		affected := map[string]bool{}
		for _, s := range sessions {
			if s.repo.name != "" {
				affected[s.repo.key] = true
			}
		}
		var other []string
		for id, s := range o.known {
			if affected[s.repo.key] && !slices.Contains(ids, id) {
				other = append(other, id)
			}
		}
		more, err := o.evidence(other, projects)
		if err != nil {
			return nil, err
		}
		sessions = append(sessions, more...)
	}
	for _, s := range sessions {
		s.Windows = slices.Clone(s.Windows)
		for i := range s.Windows {
			s.Windows[i].hint = hint{}
		}
		o.known[s.ID] = s
	}
	return sessions, nil
}

func describe(plan []change, verbose bool) {
	for _, c := range plan {
		if !verbose && !c.changed() {
			continue
		}
		if c.dest != "" {
			fmt.Printf("%s %q → %s [%s]\n", c.ID, c.Label, c.dest, c.reason)
		} else {
			fmt.Printf("%s %q → %q [%s]\n", c.ID, c.Label, c.name, c.reason)
		}
		for i, w := range c.windows {
			if verbose || c.dest != "" || w.Label != c.Windows[i].Label {
				fmt.Printf("  %s %q → %q → %s [%s]\n", w.ID, c.Windows[i].Label, w.Label, first(c.dest, c.ID), first(w.origin, "keep"))
			}
		}
	}
}

var errRevision = errors.New("Rex layout changed")

func (o *organizer) round(ids []string, answers suggestions) error {
	start := time.Now()
	return o.locked(func() error {
		for attempt := 0; ; {
			sessions, err := o.inventory(ids)
			if err != nil {
				return err
			}
			changes := o.plan(sessions)
			if o.model != "" {
				if answers == nil && o.mode != "watch" {
					batch := o.batch(changes)
					if len(batch) > 0 {
						answers = o.generate(batch)
						ids = nil
						continue
					}
				}
				o.useAnswers(changes, answers)
			}
			if o.mode != "" {
				err = o.apply(changes)
				if errors.Is(err, errRevision) && attempt == 0 {
					attempt++
					ids = nil
					continue
				}
				if err != nil {
					if o.ctx.Err() != nil {
						return o.ctx.Err()
					}
					fmt.Fprintln(os.Stderr, "Rex write interrupted, checking current layout")
					fresh, e := o.inventory(nil)
					if e == nil {
						describe(o.plan(fresh), true)
					}
					return errors.Join(err, e)
				}
				o.remember(changes)
				if o.mode == "watch" && !o.running && o.model != "" {
					if batch := o.batch(changes); len(batch) > 0 {
						o.running = true
						go func() { o.pending <- o.generate(batch) }()
					}
				}
			}
			describe(changes, o.mode != "watch")
			if o.mode != "watch" {
				count := 0
				for _, s := range sessions {
					count += len(s.Windows)
				}
				fmt.Printf("%s: %d sessions, %d windows, %s\n", first(o.mode, "preview"), len(sessions), count, time.Since(start).Round(time.Millisecond))
			}
			return nil
		}
	})
}

// Go 生成有序写入清单。用前一次写入返回的 revision 检查下一次操作，
// 向同一目标迁移的窗口共享同一条串行队列。
type operation struct {
	SID, WID, Label, Dest string
}

const writeProject = `
local revisions=rex.args.revisions
local conflict=false
local function check(id)
  local v=assert(rex.call("session.view",{session_id=id}))
  if v.revision~=revisions[id] then conflict=true; error("revision changed") end
end
local done=0
local ok,err=pcall(function()
  for id,revision in pairs(revisions) do
    local v=assert(rex.call("session.attach",{session_id=id})).view
    if v.revision~=revision then conflict=true; error("revision changed") end
  end
  for i,op in ipairs(rex.args.ops) do
    check(op.SID)
    local args={session_id=op.SID}
    local method="session.set_label"
    if op.WID~="" then
      args.window_id=op.WID
      method="session.set_window_label"
    end
    if op.Dest~="" then
      check(op.Dest)
      method="session.transfer_window"
      args.to_session_id=op.Dest
    else
      args.label=op.Label
    end
    local r=assert(rex.call(method,args))
    revisions[op.SID]=r.revision
    if op.Dest~="" then revisions[op.Dest]=r.to_revision end
    done=i
  end
end)
return {done=done,failed=err,conflict=conflict}`

const removeEmpty = `
local out={}
for id,revision in pairs(rex.args.sources) do
  local args={session_id=id}
  local v=assert(rex.call("session.attach",args)).view
  local blocks=assert(rex.call("session.list_blocks",args)).blocks
  assert(v.session_id==id and v.revision==revision and not v.windows and type(blocks)=="table","source changed")
  out[id]=false
  if next(blocks)==nil then
    assert(rex.call("session.destroy",args))
    out[id]=true
  end
end
return out`

func (o *organizer) apply(plan []change) error {
	touched := map[string]bool{}
	groups := map[string][]operation{}
	expected := map[string]change{}
	for _, c := range plan {
		expected[c.ID] = c
		if !c.changed() {
			continue
		}
		touched[c.ID] = true
		if c.dest != "" {
			touched[c.dest] = true
		}
		ops := groups[c.repo.key]
		if c.dest == "" && c.Label != c.name {
			ops = append(ops, operation{SID: c.ID, Label: c.name})
		}
		for i, w := range c.windows {
			if w.Label != c.Windows[i].Label {
				ops = append(ops, operation{SID: c.ID, WID: w.ID, Label: w.Label})
			}
			if c.dest != "" {
				ops = append(ops, operation{SID: c.ID, WID: w.ID, Dest: c.dest})
			}
		}
		groups[c.repo.key] = ops
	}
	if len(touched) == 0 {
		return nil
	}
	ids := slices.Sorted(maps.Keys(touched))
	before, err := o.views(ids)
	if err != nil {
		return err
	}
	for _, s := range before {
		c := expected[s.ID]
		if s.Revision != c.Revision || s.Label != c.Label {
			return fmt.Errorf("%w: %s", errRevision, s.ID)
		}
	}
	keys := slices.Sorted(maps.Keys(groups))
	done := make([][]operation, len(keys))
	err = rexParallel(len(keys), func(i int) error {
		ops := groups[keys[i]]
		rev := map[string]int64{}
		for _, op := range ops {
			rev[op.SID] = expected[op.SID].Revision
			if op.Dest != "" {
				rev[op.Dest] = expected[op.Dest].Revision
			}
		}
		var result struct {
			Done     int
			Failed   string
			Conflict bool
		}
		if e := o.do(writeProject, map[string]any{"ops": ops, "revisions": rev}, &result); e != nil {
			return e
		}
		if result.Done < 0 || result.Done > len(ops) {
			return errors.New("invalid Rex write count")
		}
		done[i] = ops[:result.Done]
		if result.Conflict && result.Done == 0 && len(keys) == 1 {
			return errRevision
		}
		if result.Done != len(ops) {
			return fmt.Errorf("Rex completed %d/%d operations: %s", result.Done, len(ops), result.Failed)
		}
		return nil
	})
	for _, ops := range done {
		for _, op := range ops {
			if op.Dest != "" {
				fmt.Printf("moved %s → %s (running processes retain REX_SESSION)\n", op.WID, op.Dest)
				continue
			}
			id := first(op.WID, op.SID)
			o.state[id] = digest(op.Label)
			if err != nil {
				fmt.Fprintln(os.Stderr, "renamed", id)
			}
		}
	}
	if err != nil {
		return err
	}
	after, err := o.views(ids)
	if err != nil {
		return err
	}
	labels := map[string]map[string]string{}
	sources := map[string]int64{}
	for _, s := range after {
		c := expected[s.ID]
		if c.dest != "" {
			if len(s.Windows) > 0 || s.Label != c.Label {
				return fmt.Errorf("source changed: %s", s.ID)
			}
			sources[s.ID] = s.Revision
		} else if s.Label != c.name {
			return fmt.Errorf("session label mismatch: %s", s.ID)
		}
		labels[s.ID] = map[string]string{}
		for _, w := range s.Windows {
			labels[s.ID][w.ID] = w.Label
		}
		s.repo = c.repo
		o.known[s.ID] = s
	}
	for _, id := range ids {
		c := expected[id]
		for _, w := range c.windows {
			if v, ok := labels[first(c.dest, id)][w.ID]; !ok || v != w.Label {
				return fmt.Errorf("window read-back mismatch: %s", w.ID)
			}
		}
	}
	if len(sources) == 0 {
		return nil
	}
	// Rex 没有按 revision 原子检查并删除的接口。
	var removed map[string]bool
	if err = o.do(removeEmpty, map[string]any{"sources": sources}, &removed); err != nil {
		return err
	}
	left, err := o.list()
	if err != nil {
		return err
	}
	for id := range sources {
		if _, ok := removed[id]; !ok {
			return fmt.Errorf("missing cleanup result for %s", id)
		}
		if !removed[id] {
			fmt.Println("retained detached blocks in", id)
			continue
		}
		if slices.Contains(left, id) {
			return fmt.Errorf("session still present: %s", id)
		}
		delete(o.known, id)
		delete(o.state, id)
	}
	return nil
}
