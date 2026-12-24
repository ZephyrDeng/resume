package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

type naming struct {
	Language          string
	Aliases           map[string]string
	Exclude, Conflict []string
	Keywords          []struct {
		Pattern, Label string
		re             *regexp.Regexp
	}
}

func loadNaming() (n naming, err error) {
	f, err := os.Open(home + "/.config/resume/organize.json")
	if errors.Is(err, os.ErrNotExist) {
		return n, nil
	}
	if err != nil {
		return n, err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err = dec.Decode(&n); err != nil {
		return n, fmt.Errorf("invalid organize.json: %w", err)
	}
	if dec.Decode(new(any)) != io.EOF {
		return n, errors.New("unexpected data in organize.json")
	}
	if !slices.Contains([]string{"", "native", "zh", "en"}, n.Language) {
		return n, errors.New("language must be native, zh or en")
	}
	for i := range n.Keywords {
		k := &n.Keywords[i]
		k.re, err = regexp.Compile("(?i)" + k.Pattern)
		if err != nil || k.Pattern == "" || !validLabel(k.Label) {
			return n, fmt.Errorf("invalid keyword %q", k.Pattern)
		}
	}
	return n, nil
}

func validLabel(s string) bool {
	return s != "" && utf8.RuneCountInString(s) <= 128 && !strings.HasPrefix(s, "-") && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0
}

type project struct{ key, name string }

func (n naming) project(cwd string) project {
	if !filepath.IsAbs(cwd) {
		return project{}
	}
	dir, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return project{}
	}
	root, repo := checkout(dir)
	if root == "" {
		return project{}
	}
	if !filepath.IsAbs(repo) {
		repo = filepath.Join(root, repo)
	}
	repo, err = filepath.EvalSymlinks(repo)
	if err != nil || repo == home || !exists(repo+"/.git/HEAD") {
		return project{}
	}
	base := filepath.Base(repo)
	for _, skip := range n.Exclude {
		if strings.EqualFold(base, skip) || repo == skip || dir == skip || strings.HasPrefix(dir, skip+"/") {
			return project{}
		}
	}
	name := first(n.Aliases[repo], n.Aliases[strings.ToLower(base)])
	key := repo
	// 别名只合并同一父目录下明确配置的仓库。
	if name != "" {
		key = filepath.Dir(repo) + "\x00" + name
	} else {
		name = base
	}
	if !validLabel(name) || !projectName().MatchString(name) || sensitive(name) {
		return project{}
	}
	if n.Language == "zh" {
		name += " 项目"
	}
	return project{key, name}
}

func (n naming) terminal(name string) string {
	if n.Language == "zh" {
		return strings.TrimSuffix(name, " 项目") + " 终端"
	}
	return name + " terminal"
}

type organizer struct {
	ctx                         context.Context
	log                         report
	noMove, noCleanup, noRename bool
	rex                         func(any, ...string) error
	naming
	mode, model string
	known       map[string]rexSession
	state       map[string]string
	pending     chan suggestions
	running     bool
	codexStamp  uint64
	codexIndex  map[string]string
}

func organize(args []string) error {
	mode := ""
	var model string
	explicitModel := false
	if len(args) > 0 && strings.HasPrefix(args[0], "--model") {
		explicitModel = true
		switch {
		case args[0] == "--model" && len(args) > 1:
			model, args = args[1], args[2:]
		case strings.HasPrefix(args[0], "--model="):
			model, args = args[0][8:], args[1:]
		}
	}
	if len(args) > 0 && slices.Contains([]string{"apply", "watch", "new"}, args[0]) {
		mode, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("resume --rename", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), `resume --rename [apply|watch] [--model haiku|pi:provider/model]   (default: preview)
resume --rename watch [--interval 60]
  [--terminal rex|tmux|kitty|wezterm|ghostty|terminal|iterm2] [--take-over-tmux]
  [--rename-only|--cleanup-only] [--labels=false] [--move=false] [--cleanup=false] [--verbose]
resume --rename new [-c DIR] [--name SESSION] [--window TITLE] [-- COMMAND ...]`)
	}
	var name, window, cwd string
	var interval int
	var only, inspectEmpty, move, cleanup, rename, verbose, takeOver bool
	terminal := fs.String("terminal", "rex", "terminal")
	if mode == "new" {
		fs.StringVar(&cwd, "c", ".", "directory")
		fs.StringVar(&cwd, "cwd", ".", "directory")
		fs.StringVar(&name, "name", "", "session")
		fs.StringVar(&window, "window", "", "window")
	} else {
		fs.BoolVar(&takeOver, "take-over-tmux", false, "disable automatic-rename")
		fs.BoolVar(&inspectEmpty, "cleanup-only", false, "inspect empty Rex sessions without renaming or moving")
		fs.BoolVar(&only, "rename-only", false, "never transfer or clean")
		fs.BoolVar(&rename, "labels", true, "rename sessions and windows")
		fs.BoolVar(&move, "move", true, "move idle windows")
		fs.BoolVar(&cleanup, "cleanup", true, "check emptied sources for safe cleanup")
		fs.BoolVar(&verbose, "verbose", false, "show individual skips")
		fs.StringVar(&model, "model", model, "model")
		if mode == "watch" {
			fs.IntVar(&interval, "interval", 60, "seconds")
		}
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 && (mode != "new" || len(args) == fs.NArg() || args[len(args)-fs.NArg()-1] != "--") {
		return errors.New("unexpected arguments, use new -- COMMAND")
	}
	if mode == "watch" && (interval < 1 || interval > int((1<<63-1)/time.Second)) {
		return errors.New("invalid --interval")
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "model" {
			explicitModel = true
		}
	})
	if explicitModel && (mode == "new" || !regexp.MustCompile(`^(haiku|pi:[\w.][\w.-]*/[\w./:@-]+)$`).MatchString(model)) {
		return errors.New("expected --model haiku or pi:provider/model for preview, apply or watch")
	}
	if !filepath.IsAbs(home) {
		return errors.New("HOME must be absolute")
	}
	n, err := loadNaming()
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	o := organizer{ctx: ctx, naming: n, mode: mode, model: model, known: map[string]rexSession{}, pending: make(chan suggestions, 1)}
	if inspectEmpty {
		if only || !cleanup || *terminal != "rex" {
			return errors.New("--cleanup-only requires Rex and cannot be combined with --rename-only or --cleanup=false")
		}
		move, rename = false, false
	}
	if only && !rename || !rename && model != "" {
		return errors.New("incompatible label options")
	}
	o.noMove, o.noCleanup, o.noRename = only || !move, only || !cleanup, !rename
	o.log.verbose = verbose
	if *terminal != "rex" {
		if mode == "new" || model != "" || !rename {
			return errors.New("new, models and move-only are Rex-specific")
		}
		return o.terminalLoop(*terminal, takeOver, interval)
	}
	o.rex = localRex(ctx)
	switch mode {
	case "watch":
		return o.watch(time.Duration(interval) * time.Second)
	case "new":
		return o.locked(func() error { return o.create(cwd, name, window, fs.Args()) })
	default:
		return o.round(nil, nil)
	}
}

func digest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func (o *organizer) locked(run func() error) error {
	dir := home + "/.local/state/rex-rename"
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(dir+"/lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	path := dir + "/labels.json"
	prev := map[string]string{}
	if err = readJSON(path, &prev); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if prev == nil {
		return errors.New("invalid labels.json")
	}
	o.state = maps.Clone(prev)
	err = run()
	if o.mode == "" || maps.Equal(prev, o.state) {
		return err
	}
	// 部分成功也要留下已写标签的摘要。
	tmp, e := os.CreateTemp(dir, "labels-*")
	if e != nil {
		return errors.Join(err, e)
	}
	defer os.Remove(tmp.Name())
	e = json.NewEncoder(tmp).Encode(o.state)
	if e = errors.Join(e, tmp.Close()); e == nil {
		e = os.Rename(tmp.Name(), path)
	}
	return errors.Join(err, e)
}

func (o *organizer) create(cwd, name, label string, cmd []string) error {
	dir, err := filepath.Abs(cwd)
	if err != nil {
		return err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	manualName, manualWindow := name != "", label != ""
	if name == "" {
		name = o.project(dir).name
	}
	if label == "" {
		label = o.terminal(name)
	}
	if !validLabel(name) || !validLabel(label) {
		return errors.New("use --name and --window with plain labels (Git project or --name required)")
	}
	args := []string{"new", "--json", "-c", dir, "--window", label, name}
	if len(cmd) > 0 {
		args = append(append(args, "--"), cmd...)
	}
	var created struct {
		ID      string      `json:"session_id"`
		Windows []rexWindow `json:"initial_windows"`
	}
	if err = o.rex(&created, args...); err != nil {
		return err
	}
	fmt.Println(created.ID)
	s, err := o.inspect(created.ID)
	if err != nil {
		return err
	}
	if len(created.Windows) != 1 || len(s.Windows) == 0 || s.Label != name || s.Windows[0].ID != created.Windows[0].ID || s.Windows[0].Label != label {
		return errors.New("creation read-back mismatch")
	}
	for id, manual := range map[string]bool{s.ID: manualName, s.Windows[0].ID: manualWindow} {
		if manual {
			o.state[id] = "manual"
		} else if id == s.ID {
			o.state[id] = digest(name)
		} else {
			o.state[id] = digest(label)
		}
	}
	return nil
}
