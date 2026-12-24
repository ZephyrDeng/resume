package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode"
)

func atomicJSON(path string, v any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".resume-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(v)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), path)
	}
	return err
}

func fileLock(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("busy: %w", err)
	}
	return func() { f.Close() }, nil
}
func savedPath() string { return home + "/.local/share/resume/searches.json" }
func favorites() (map[string]string, error) {
	m := map[string]string{}
	if !filepath.IsAbs(home) {
		return nil, errors.New("HOME must be absolute")
	}
	err := readJSON(savedPath(), &m)
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errors.New("invalid saved searches")
	}
	return m, nil
}
func saved(args []string) error {
	usage := errors.New("resume --saved list | save NAME QUERY… | edit NAME QUERY… | delete NAME | run NAME [--json]")
	if len(args) == 0 {
		args = []string{"list"}
	}
	op := args[0]
	if op != "run" && op != "list" {
		if !filepath.IsAbs(home) {
			return errors.New("HOME must be absolute")
		}
		unlock, err := fileLock(savedPath() + ".lock")
		if err != nil {
			return err
		}
		defer unlock()
	}
	m, err := favorites()
	if err != nil {
		return err
	}
	if op == "list" && len(args) == 1 {
		for _, k := range slices.Sorted(maps.Keys(m)) {
			fmt.Printf("%q\t%q\n", k, m[k])
		}
		return nil
	}
	if len(args) < 2 || !validLabel(args[1]) {
		return usage
	}
	name := args[1]
	q, exists := m[name]
	if op != "save" && !exists {
		return fmt.Errorf("unknown saved search %q", name)
	}
	switch op {
	case "run":
		if len(args) == 2 {
			return cli([]string{"--", q})
		}
		if len(args) == 3 && args[2] == "--json" {
			return cli([]string{"--json", "--", q})
		}
		return usage
	case "save", "edit":
		if op == "save" && exists {
			return errors.New("name already exists, use edit")
		}
		q = strings.TrimSpace(strings.Join(args[2:], " "))
		if q == "" || len(q) > 4096 || strings.ContainsFunc(q, unicode.IsControl) {
			return usage
		}
		m[name] = q
	case "delete":
		if len(args) != 2 {
			return usage
		}
		delete(m, name)
	default:
		return usage
	}
	return atomicJSON(savedPath(), m)
}
