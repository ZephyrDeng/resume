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
		return n, fmt.Errorf("organize.json 格式有误，%w", err)
	}
	if dec.Decode(new(any)) != io.EOF {
		return n, errors.New("organize.json 有多余内容")
	}
	if !slices.Contains([]string{"", "native", "zh", "en"}, n.Language) {
		return n, errors.New("language 只支持 native、zh 或 en")
	}
	for i := range n.Keywords {
		k := &n.Keywords[i]
		k.re, err = regexp.Compile("(?i)" + k.Pattern)
		if err != nil || k.Pattern == "" || !validLabel(k.Label) {
			return n, fmt.Errorf("关键词规则 %q 无效", k.Pattern)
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
	ctx                                context.Context
	log                                report
	noMove, noCleanup, noRename, force bool
	rex                                func(any, ...string) error
	naming
	mode, model string
	nextWindow  string
	known       map[string]rexSession
	state       map[string]string
	pending     chan suggestions
	tried       map[string]string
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
		fmt.Fprintln(fs.Output(), `resume --rename [apply] [--force]   默认预览
resume --rename watch [--interval 60]
  [--model haiku|pi:provider/model]
  [--terminal rex|tmux|kitty|wezterm|ghostty|terminal|iterm2] [--take-over-tmux]
  [--rename-only|--cleanup-only] [--labels=false] [--move=false] [--cleanup=false] [--verbose]
resume --rename new [-c DIR] [--name SESSION] [--window TITLE] [-- COMMAND ...]

默认整理当前终端，认不出时用 Rex，--terminal 可指定。--rename-only 只改名，跳过迁移和清理。--verbose 显示跳过原因和可补名的窗口数。
--force 仅用于预览和 apply，可覆盖手工标题，配合 --model 刷新已缓存的标题。手工命名的 Rex 会话仍不参与归并。
每次最多补名 12 个窗口，成功执行后可重复命令继续下一批。预览不推进进度。
Rex 窗口缺少可用标题时，可用 Claude Code 或 pi 补名。预览也会发送筛查后的短请求，可能产生费用。
  resume --rename --rename-only --model haiku
  resume --rename apply --rename-only --model haiku
  pi --list-models    查看可用于 --model pi:提供方/模型ID 的模型`)
	}
	var name, window, cwd string
	var interval int
	var only, inspectEmpty, move, cleanup, rename, verbose, takeOver, force bool
	terminal := fs.String("terminal", "", "terminal")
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
		fs.BoolVar(&force, "force", false, "override manual labels and cached model titles")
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
		return errors.New("参数多余，启动命令请用 new -- COMMAND")
	}
	if mode == "watch" && (interval < 1 || interval > int((1<<63-1)/time.Second)) {
		return errors.New("--interval 需为有效的正整数秒数")
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "model" {
			explicitModel = true
		}
	})
	if explicitModel && (mode == "new" || !regexp.MustCompile(`^(haiku|pi:[\w.][\w.-]*/[\w./:@-]+)$`).MatchString(model)) {
		return errors.New("预览、apply 和 watch 可用 --model haiku 或 --model pi:提供方/模型ID")
	}
	if !filepath.IsAbs(home) {
		return errors.New("HOME 必须为绝对路径")
	}
	n, err := loadNaming()
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	o := organizer{ctx: ctx, naming: n, mode: mode, model: model, known: map[string]rexSession{}, pending: make(chan suggestions, 1)}
	if *terminal == "" {
		*terminal = "rex"
		// 默认整理当前终端。只有 Rex 能做的事、认不出的终端（比如开机自启的 watch）仍用 Rex
		app := here()
		known := slices.ContainsFunc(apps, func(a struct{ name, app string }) bool { return a.app == app })
		if known && app != "Rex" && mode != "new" && model == "" && rename && !inspectEmpty {
			*terminal = strings.ToLower(app)
			fmt.Fprintf(os.Stderr, "整理当前终端 %s 的标题。要整理 Rex，加 --terminal rex\n", app)
		}
	}
	if inspectEmpty {
		if only || !cleanup || *terminal != "rex" {
			return errors.New("--cleanup-only 仅适用于 Rex，不能与 --rename-only 或 --cleanup=false 同用")
		}
		move, rename = false, false
	}
	if force && (mode == "watch" || !rename) {
		return errors.New("改名参数冲突，--force 不能与 watch、--labels=false 或 --cleanup-only 同用")
	}
	if !rename && (only || model != "") {
		return errors.New("改名参数冲突，请检查 --labels、--rename-only 和 --model")
	}
	o.noMove, o.noCleanup, o.noRename, o.force = only || !move, only || !cleanup, !rename, force
	o.log.verbose = verbose
	if *terminal != "rex" {
		if mode == "new" || model != "" || !rename {
			return errors.New("只有 Rex 支持 new、模型命名或仅迁移")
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
		return errors.New("labels.json 格式有误")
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
		return errors.New("请用 --name 和 --window 指定有效名称，非 Git 目录必须提供 --name")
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
		return errors.New("创建后读回的会话或窗口与预期不符")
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
