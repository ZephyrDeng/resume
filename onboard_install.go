package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

//go:embed extensions/resume.ts
var piHook string

const (
	skillSuffix = "/skills/resume-context/SKILL.md"
	skillFile   = "/.agents" + skillSuffix
)

func claudeSkillDir() string { return absPath("CLAUDE_CONFIG_DIR", home+"/.claude") }

func skillAt(base string) bool {
	st, err := os.Stat(base + skillSuffix)
	return err == nil && st.Mode().IsRegular() && st.Size() > 0
}

func hasSkill() bool {
	return skillAt(home+"/.agents") || skillAt(claudeSkillDir()) || skillAt(codexDir()) ||
		skillAt(home+"/.gemini/config") || skillAt(piBase())
}

func piBase() string { return absPath("PI_CODING_AGENT_DIR", home+"/.pi/agent") }

func hasPiHook() bool {
	if data, err := os.ReadFile(piBase() + "/extensions/resume.ts"); err == nil && bytes.Contains(data, []byte("--hook")) {
		return true
	}
	var cfg struct{ Packages []json.RawMessage }
	if readJSON(piBase()+"/settings.json", &cfg) == nil {
		for _, pkg := range cfg.Packages {
			var source string
			if json.Unmarshal(pkg, &source) == nil && strings.EqualFold(strings.SplitN(source, "@", 2)[0], "git:github.com/zephyrdeng/resume") {
				return true
			}
		}
	}
	return false
}

// Existing skills and extensions may be symlinks or maintained by a package manager.
func installBundled(path, body string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".resume-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(body)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := os.Link(f.Name(), path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errors.New("目标位置已有文件，已保留原件")
		}
		return err
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != body {
		return errors.New("写入后没能核对文件，请检查安装目录")
	}
	return nil
}

func agyHooksPath() string { return home + "/.gemini/config/hooks.json" }

func hasAgyHook() bool {
	var cfg struct {
		Resume map[string][]struct{ Command string }
	}
	if readJSON(agyHooksPath(), &cfg) != nil {
		return false
	}
	for _, event := range []string{"SessionStart", "Stop"} {
		found := false
		for _, h := range cfg.Resume[event] {
			if strings.Contains(h.Command, "resume") && strings.Contains(h.Command, "--hook") {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func installAgyHook() error {
	path := agyHooksPath()
	unlock, err := fileLock(path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	if hasAgyHook() {
		return nil
	}
	if st, err := os.Lstat(path); err == nil && !st.Mode().IsRegular() {
		return errors.New("hooks.json 是链接或特殊文件，请手动配置")
	}
	cfg := map[string]json.RawMessage{}
	data, err := os.ReadFile(path)
	if !errors.Is(err, os.ErrNotExist) && (err != nil || json.Unmarshal(data, &cfg) != nil || cfg == nil || cfg["resume"] != nil) {
		return errors.New("请检查 hooks.json 的格式或已有的 resume 项，原文件已保留")
	}
	cfg["resume"] = json.RawMessage(`{"SessionStart":[{"type":"command","command":"resume --hook","timeout":5}],"Stop":[{"type":"command","command":"resume --hook","timeout":5}]}`)
	now, check := os.ReadFile(path)
	stillMissing := errors.Is(check, os.ErrNotExist) && errors.Is(err, os.ErrNotExist)
	if !stillMissing && (check != nil || err != nil || !bytes.Equal(now, data)) {
		return errors.New("hooks.json 刚刚有变动，请重新打开 resume onboard")
	}
	if err := atomicJSON(path, cfg); err != nil {
		return err
	}
	if !hasAgyHook() {
		return errors.New("请检查 hooks.json，写入后没能核对分支记录设置")
	}
	return nil
}
