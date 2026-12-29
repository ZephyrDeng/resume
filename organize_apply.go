package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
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
		// --force 只授权覆盖首次扫描时的标题，等待模型期间的新改动需重新预览。
		if o.force && len(o.known) > 0 {
			for _, s := range sessions {
				if !s.sameView(o.known[s.ID]) {
					return nil, fmt.Errorf("%w: %s", errRevision, s.ID)
				}
			}
		}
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
			if !alive[k] && (strings.HasPrefix(k, "model:") || strings.HasPrefix(k, "session:") || strings.HasPrefix(k, "window:")) {
				delete(o.state, k)
			}
		}
		for id := range o.tried {
			if !alive[id] {
				delete(o.tried, id)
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

var errRevision = errors.New("Rex 布局已变化")

func (s rexSession) sameView(other rexSession) bool {
	return s.Revision == other.Revision && s.Label == other.Label && slices.EqualFunc(s.Windows, other.Windows, func(a, b rexWindow) bool {
		return a.ID == b.ID && a.Label == b.Label && a.Focus == b.Focus
	})
}

func (o *organizer) round(ids []string, answers suggestions) (out error) {
	o.log = report{verbose: o.log.verbose}
	defer func() { o.log.summary(o.mode, out) }()
	return o.locked(func() error {
		if o.noMove && o.noRename && !o.noCleanup {
			return o.inspectEmpty(ids)
		}
		for attempt := 0; ; {
			sessions, err := o.inventory(ids)
			if err != nil {
				return err
			}
			changes := o.plan(sessions)
			if o.model == "" && !o.noRename && o.mode != "watch" && attempt == 0 && o.log.verbose {
				fmt.Fprintf(os.Stderr, "本地命名 · 下一批可用模型补名 %d 个窗口（--model haiku 或 --model pi:提供方/模型ID）\n", len(o.batch(changes)))
			}
			if o.model != "" {
				if answers == nil && o.mode != "watch" {
					batch := o.batch(changes)
					if len(batch) > 0 {
						answers = o.generate(batch)
						ids = nil
						continue
					}
					if attempt == 0 {
						fmt.Fprintln(os.Stderr, "没有需要补名且通过筛查的新请求，未调用模型")
					}
				}
				o.useAnswers(changes, answers)
			}
			o.explain(changes)
			if o.mode != "" {
				err = o.apply(changes)
				if errors.Is(err, errRevision) && attempt == 0 && !o.force {
					o.log = report{verbose: o.log.verbose}
					attempt++
					ids = nil
					continue
				}
				if err != nil {
					return err
				}
				o.remember(changes)
				if o.mode == "watch" && !o.running && o.model != "" {
					if batch := o.batch(changes); len(batch) > 0 {
						// 监听期间同一请求只尝试一次，避免模型失败时循环计费。
						if o.tried == nil {
							o.tried = map[string]string{}
						}
						for _, item := range batch {
							o.tried[item.wid] = item.key
						}
						o.running = true
						go func() { o.pending <- o.generate(batch) }()
					}
				}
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
-- Recheck the complete split set immediately before each transfer.
local function check_blocks(id)
  local guards=assert(rex.args.guards[id])
  assert(#guards>0,"missing blocks")
  local host=assert(rex.call("server.status")).host_id
  for _,g in ipairs(guards) do
    assert(g.Host==host and host~="","remote block")
    local function get(m)
      return assert(rex.call("block.method",{session_id=id,block_id=g.BID,method=m}))
    end
    local p=assert(get("process").foreground)
    assert(p.pid==g.PID and p.cwd==g.Cwd,"process changed")
    local busy=false
    for _,r in ipairs(assert(get("program_status").records)) do
      if r.state=="working" or r.state=="blocked" then busy=true end
    end
    assert(busy==g.Busy,"activity changed")
  end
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
      check_blocks(op.SID)
      check_blocks(op.Dest)
      check(op.SID)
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
    if op.Dest~="" then
      for _,guard in ipairs(rex.args.windows[op.WID]) do
        local source=rex.args.guards[op.SID]
        for j,g in ipairs(source) do
          if g.BID==guard then table.insert(rex.args.guards[op.Dest],table.remove(source,j)); break end
        end
      end
    end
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
  -- No conditional destroy in Rex. Never send an unconditional destroy.
  if next(blocks)==nil then out[id]="Rex 不支持原子清理"
  else out[id]="仍有独立分屏" end
end
return out`

// A standalone cleanup audit must not depend on a project or a foreground
// process (an empty session has neither). Always retain on this API.
func (o *organizer) inspectEmpty(ids []string) error {
	if ids == nil {
		var err error
		ids, err = o.list()
		if err != nil {
			return err
		}
	}
	sessions, err := o.views(ids)
	if err != nil {
		return err
	}
	empty := map[string]int64{}
	for _, s := range sessions {
		o.known[s.ID] = s
		if len(s.Windows) != 0 {
			o.log.skip(s.ID, "保留会话，仍有窗口")
			continue
		}
		empty[s.ID] = s.Revision
	}
	if len(empty) == 0 {
		return nil
	}
	var reasons map[string]string
	if err := o.do(removeEmpty, map[string]any{"sources": empty}, &reasons); err != nil {
		return err
	}
	for _, id := range slices.Sorted(maps.Keys(empty)) {
		reason := reasons[id]
		if reason == "" {
			return fmt.Errorf("缺少 %s 的清理状态", id)
		}
		o.log.skip(id, "保留会话，"+reason)
	}
	return nil
}

func (o *organizer) apply(plan []change) error {
	guards := map[string][]blockGuard{}
	windows := map[string][]string{}
	old := map[string]string{}
	touched := map[string]bool{}
	groups := map[string][]operation{}
	expected := map[string]change{}
	for _, c := range plan {
		expected[c.ID] = c
		guards[c.ID] = c.guards
		old[c.ID] = c.Label
		for _, w := range c.Windows {
			old[w.ID] = w.Label
			for _, layer := range w.Layers {
				for _, b := range layer.Blocks {
					windows[w.ID] = append(windows[w.ID], b.ID)
				}
			}
		}
		if c.dest != "" && (o.noMove || c.busy) {
			return errors.New("无法安全迁移窗口")
		}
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
		if !s.sameView(c.rexSession) {
			return fmt.Errorf("%w: %s", errRevision, s.ID)
		}
	}
	keys := slices.Sorted(maps.Keys(groups))
	done := make([]int, len(keys))
	err = rexParallel(len(keys), func(i int) error {
		done[i] = -1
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
		projectGuards := map[string][]blockGuard{}
		projectWindows := map[string][]string{}
		for _, op := range ops {
			if op.Dest != "" {
				projectGuards[op.SID] = guards[op.SID]
				projectGuards[op.Dest] = guards[op.Dest]
				projectWindows[op.WID] = windows[op.WID]
			}
		}
		if e := o.do(writeProject, map[string]any{"ops": ops, "revisions": rev, "guards": projectGuards, "windows": projectWindows}, &result); e != nil {
			return e
		}
		if result.Done < 0 || result.Done > len(ops) {
			return errors.New("Rex 返回的写入次数无效")
		}
		done[i] = result.Done
		if result.Conflict && result.Done == 0 && len(keys) == 1 {
			return errRevision
		}
		if result.Done != len(ops) {
			return fmt.Errorf("Rex 已完成 %d/%d 项操作，%s", result.Done, len(ops), result.Failed)
		}
		return nil
	})
	if errors.Is(err, errRevision) {
		return err
	}
	after, readErr := o.views(ids)
	err = errors.Join(err, readErr)
	owner, labels := map[string]string{}, map[string]string{}
	for _, s := range after {
		labels[s.ID] = s.Label
		for _, w := range s.Windows {
			if _, dup := owner[w.ID]; dup {
				owner[w.ID] = "ambiguous"
			} else {
				owner[w.ID] = s.ID
			}
			labels[w.ID] = w.Label
		}
	}
	for i, key := range keys {
		for j, op := range groups[key] {
			id := first(op.WID, op.SID)
			kind, from, to := "rename", old[id], op.Label
			dest := expected[op.SID].dest
			ok := labels[id] == op.Label && (op.WID == "" || owner[id] == op.SID || dest != "" && owner[id] == dest)
			if op.Dest != "" {
				kind, from, to = "move", op.SID, op.Dest
				ok = owner[id] == op.Dest
			}
			status := "confirmed"
			switch {
			case done[i] < 0:
				status = "unconfirmed (missing ACK)"
			case j >= done[i]:
				o.log.skip(id, "操作中断，未收到确认")
				continue
			case !ok:
				status = "unconfirmed (read-back failed)"
				if readErr == nil {
					err = errors.Join(err, fmt.Errorf("读回结果与预期不符，%s", id))
				}
			case kind == "rename":
				if op.WID == "" && o.force && !o.eligible(expected[op.SID].rexSession) {
					// 即使已经改成项目名，下次整理也不能自动归并原来的手工会话。
					o.state[id] = "manual"
				} else {
					o.state[id] = digest(op.Label)
				}
			}
			o.log.change(status, kind, id, from, to)
		}
	}
	if err != nil {
		return err
	}
	bySession := map[string]map[string]string{}
	sources := map[string]int64{}
	for _, s := range after {
		c := expected[s.ID]
		if c.dest != "" {
			if len(s.Windows) > 0 || s.Label != c.Label {
				return fmt.Errorf("来源会话已变化，%s", s.ID)
			}
			sources[s.ID] = s.Revision
		} else if s.Label != c.name {
			return fmt.Errorf("会话名称与预期不符，%s", s.ID)
		}
		bySession[s.ID] = map[string]string{}
		for _, w := range s.Windows {
			bySession[s.ID][w.ID] = w.Label
		}
		s.repo = c.repo
		o.known[s.ID] = s
	}
	for _, id := range ids {
		c := expected[id]
		for _, w := range c.windows {
			if v, ok := bySession[first(c.dest, id)][w.ID]; !ok || v != w.Label {
				return fmt.Errorf("窗口读回结果与预期不符，%s", w.ID)
			}
		}
	}
	if len(sources) == 0 {
		return nil
	}
	// Rex 没有按 revision 原子检查并删除的接口。
	if o.noCleanup {
		for id := range sources {
			o.log.skip(id, "已关闭清理")
		}
		return nil
	}
	var removed map[string]string
	if err = o.do(removeEmpty, map[string]any{"sources": sources}, &removed); err != nil {
		return err
	}
	left, err := o.list()
	if err != nil {
		return err
	}
	for id := range sources {
		if _, ok := removed[id]; !ok {
			return fmt.Errorf("缺少 %s 的清理结果", id)
		}
		if reason := removed[id]; reason != "" {
			o.log.skip(id, "保留会话，"+reason)
			continue
		}
		if slices.Contains(left, id) {
			return fmt.Errorf("会话仍然存在，%s", id)
		}
		o.log.change("confirmed", "cleanup", id, expected[id].Label, "已删除")
		delete(o.known, id)
		delete(o.state, id)
	}
	return nil
}
