package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"time"
)

type rexEvent struct {
	Type    string
	Payload struct {
		ID      string `json:"session_id"`
		Session rexSession
		Event   struct {
			Type    string
			Payload struct {
				Revision int64
				ID       string `json:"window_id"`
			}
		}
	}
}

func (e rexEvent) target(known map[string]rexSession) string {
	p := e.Payload
	switch e.Type {
	case "session_created":
		if _, exists := known[p.Session.ID]; !exists {
			return p.Session.ID
		}
	case "session_destroyed":
		delete(known, p.ID)
	case "session_event":
		s := known[p.ID]
		switch p.Event.Type {
		case "window_created":
			for _, w := range s.Windows {
				if w.ID == p.Event.Payload.ID {
					return ""
				}
			}
			return p.ID
		case "session_view_changed":
			if s.ID != "" && p.Event.Payload.Revision > s.Revision {
				return p.ID
			}
		}
	}
	return ""
}

func (o *organizer) watch(interval time.Duration) error {
	fmt.Printf("Watching local Rex, rechecking every %s. Ctrl+C to stop.\n", interval)
	for o.ctx.Err() == nil {
		o.follow(interval)
		if o.ctx.Err() != nil {
			break
		}
		fmt.Fprintln(os.Stderr, "Rex disconnected, retrying in 3s")
		select {
		case <-o.ctx.Done():
		case <-time.After(3 * time.Second):
		}
	}
	if o.running {
		<-o.pending
	}
	return nil
}

func (o *organizer) follow(interval time.Duration) {
	ctx, cancel := context.WithCancel(o.ctx)
	defer cancel()
	cmd := rexCmd(ctx, "events", "--json")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	if err = cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	events := make(chan rexEvent, 64)
	go func() {
		defer close(events)
		in := bufio.NewScanner(stdout)
		in.Buffer(nil, 1<<20)
		for in.Scan() {
			var e rexEvent
			if json.Unmarshal(in.Bytes(), &e) != nil {
				return
			}
			if e.Type == "session_event" && e.Payload.Event.Type != "window_created" && e.Payload.Event.Type != "session_view_changed" {
				continue
			}
			select {
			case events <- e:
			case <-ctx.Done():
				return
			}
		}
	}()
	defer func() { cancel(); cmd.Wait() }()
	due := time.NewTicker(interval)
	defer due.Stop()
	var timer <-chan time.Time
	changed := map[string]bool{}
	run := func(ids []string, answers suggestions) {
		if err := o.round(ids, answers); err != nil && ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	run(nil, nil)
	for {
		select {
		case <-ctx.Done():
			return
		case result := <-o.pending:
			o.running = false
			run(nil, result)
		case <-due.C:
			clear(changed)
			timer = nil
			run(nil, nil)
		case e, ok := <-events:
			if !ok {
				return
			}
			if id := e.target(o.known); fullID(id, "session") {
				changed[id] = true
				if timer == nil {
					timer = time.After(350 * time.Millisecond)
				}
			}
			if e.Type == "session_destroyed" {
				delete(changed, e.Payload.ID)
			}
		case <-timer:
			timer = nil
			if len(changed) > 0 {
				run(slices.Sorted(maps.Keys(changed)), nil)
				clear(changed)
			}
		}
	}
}
