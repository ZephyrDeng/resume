package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// Keep the key with the service it belongs to. Never copy shell credentials to disk.
type settings struct {
	Rank    string `json:"rank,omitempty"`
	Suggest string `json:"suggest,omitempty"`
	Archive string `json:"archive,omitempty"`
	URL     string `json:"url,omitempty"`
	Key     string `json:"key,omitempty"`
}

func settingsPath() string { return home + "/.config/resume/settings.json" }

func readSettings() (settings, error) {
	if !filepath.IsAbs(home) {
		return settings{}, errors.New("HOME 必须为绝对路径")
	}
	f, err := os.Open(settingsPath())
	if errors.Is(err, os.ErrNotExist) {
		return settings{}, nil
	}
	if err != nil {
		return settings{}, err
	}
	defer f.Close()
	var cfg *settings
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if dec.Decode(&cfg) != nil || cfg == nil || dec.Decode(new(any)) != io.EOF {
		return settings{}, errors.New("请检查 ~/.config/resume/settings.json 的格式，原文件已保留")
	}
	if err := cfg.validate(); err != nil {
		return settings{}, err
	}
	return *cfg, nil
}

func (c settings) validate() error {
	switch c.Rank {
	case "", "local", "manual", "auto":
	default:
		return errors.New("rank 可选 local、manual 或 auto")
	}
	switch c.Suggest {
	case "", "local", "gemma4", "jev":
	default:
		return errors.New("suggest 可选 local、gemma4 或 jev")
	}
	if c.Archive != "" && (!filepath.IsAbs(c.Archive) || filepath.Clean(c.Archive) == "/" || strings.ContainsFunc(c.Archive, unicode.IsControl)) {
		return errors.New("请填写归档目录的完整路径")
	}
	if c.URL != "" {
		u, err := url.Parse(c.URL)
		if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(c.URL, "?#{}\\") || strings.ContainsAny(u.Path, "[]") {
			return errors.New("请只填服务地址，把密钥留到下一步")
		}
		ip, _ := netip.ParseAddr(u.Hostname())
		if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || ip.IsLoopback())) {
			return errors.New("请填 HTTPS 服务地址，本机也可用 http://127.0.0.1:端口。密钥请单独填")
		}
	}
	if c.Key != "" && (c.URL == "" || strings.ContainsFunc(c.Key, unicode.IsControl)) {
		return errors.New("请检查 Jev 地址和密钥")
	}
	return nil
}

func (c settings) service() (string, string) {
	// An explicitly empty URL is the per-command privacy switch.
	if v, ok := os.LookupEnv("RESUME_JEV_URL"); ok {
		return strings.TrimRight(v, "/"), os.Getenv("RESUME_JEV_KEY")
	}
	return c.URL, c.Key
}

func (c settings) apply() {
	jevURL, jevKey = c.service()
	// The legacy delay controls the picker only. Onboard's manual choice covers scripts too.
	jevDelay = envOr("RESUME_JEV_DELAY", "300ms")
	jevManualOnly = c.Rank == "manual"
	if c.Rank == "local" {
		jevURL, jevKey = "", ""
	} else if jevManualOnly {
		jevDelay = "manual"
	}
	suggestMode = envOr("RESUME_SUGGEST", c.Suggest)
	archive = strings.TrimRight(envOr("RESUME_ARCHIVE", c.Archive), "/")
}

func loadSettings() error {
	c, err := readSettings()
	if err == nil {
		c.apply()
	}
	return err
}

func hasManifest(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, "MANIFEST.tsv"))
	return err == nil && st.Mode().IsRegular()
}

func (c settings) save(old settings) error {
	if err := c.validate(); err != nil {
		return err
	}
	unlock, err := fileLock(settingsPath() + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	if st, err := os.Lstat(settingsPath()); err == nil && !st.Mode().IsRegular() {
		return errors.New("settings.json 是链接或特殊文件，请手动修改")
	}
	if current, err := readSettings(); err != nil || current != old {
		return errors.New("设置刚刚有变动，请重新打开 resume onboard")
	}
	if c != old {
		if err := atomicJSON(settingsPath(), c); err != nil {
			return fmt.Errorf("保存失败：%w", err)
		}
	}
	got, err := readSettings()
	if err != nil || got != c {
		return errors.New("写入后没能核对设置，请检查 ~/.config/resume/settings.json")
	}
	return nil
}
