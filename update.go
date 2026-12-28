package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"
)

const projectModule = "github.com/ZephyrDeng/resume"
const githubAPI = "https://api.github.com/"
const latestPath = "repos/ZephyrDeng/resume/releases/latest"

type release struct {
	Tag               string `json:"tag_name"`
	Draft, Prerelease bool
	Assets            []struct{ Name, Digest string }
}

func installedVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		return info.Main.Version
	}
	return "(devel)"
}
func versionNumbers(v string) []int {
	if !strings.HasPrefix(v, "v") {
		return nil
	}
	fields := strings.Split(v[1:], ".")
	if len(fields) != 3 {
		return nil
	}
	out := make([]int, 3)
	for i, f := range fields {
		n, e := strconv.Atoi(f)
		if e != nil || n < 0 || strconv.Itoa(n) != f {
			return nil
		}
		out[i] = n
	}
	return out
}
func assetName(platform, arch string) (string, error) {
	osName := map[string]string{"linux": "Linux", "darwin": "Darwin"}[platform]
	cpu := map[string]string{"amd64": "x86_64", "arm64": "arm64"}[arch]
	if osName == "" || cpu == "" {
		return "", errors.New("unsupported platform")
	}
	if platform == "linux" && arch == "arm64" {
		cpu = "aarch64"
	}
	return "resume_" + osName + "_" + cpu + ".tar.gz", nil
}

// Keep HTTP and platform network libraries out of normal search startup.
func fetchRelease(url string, limit int64, progress io.Writer) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	meter := "-sS"
	if progress != nil {
		meter = "--progress-bar"
	}
	c := exec.CommandContext(ctx, "curl", "-q", "-fL", meter, "--proto", "=https", "--proto-redir", "=https", "--max-redirs", "4", "--connect-timeout", "5", "--max-filesize", strconv.FormatInt(limit, 10), url)
	c.Stderr = progress
	p, err := c.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = c.Start(); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(p, limit+1))
	if int64(len(data)) > limit {
		err = errors.New("oversized release download")
	}
	if err != nil {
		cancel()
	}
	if err = errors.Join(err, c.Wait()); err != nil {
		return nil, fmt.Errorf("GitHub download failed (%s): %w", url, err)
	}
	return data, nil
}

// Anonymous calls share 60 requests per hour per IP, so a shared proxy exit can
// run out. gh then retries on the user's own quota, without exposing its token here.
func latestRelease() ([]byte, error) {
	raw, err := fetchRelease(githubAPI+latestPath, 1<<20, nil)
	if err == nil {
		return raw, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	gh := exec.CommandContext(ctx, "gh", "api", "--hostname", "github.com", latestPath)
	gh.Env = append(os.Environ(), "CLICOLOR_FORCE=0", "GH_FORCE_TTY=") // either one colors the JSON
	if raw, e := gh.Output(); e == nil {
		return raw, nil
	}
	// curl's exit code is the same for every HTTP error; this endpoint is free to call.
	var quota struct {
		Resources struct {
			Core struct{ Limit, Remaining, Reset int64 }
		}
	}
	raw, e := fetchRelease(githubAPI+"rate_limit", 1<<16, nil)
	if core := &quota.Resources.Core; e == nil && json.Unmarshal(raw, &quota) == nil && core.Limit > 0 && core.Remaining == 0 {
		return nil, fmt.Errorf("GitHub anonymous API quota used up for this IP (%d per hour), resets at %s; retry then, or run gh auth login to use your own quota", core.Limit, time.Unix(core.Reset, 0).Format("15:04"))
	}
	return nil, err
}

func (r release) verify(name string, b []byte) error {
	want := fmt.Sprintf("sha256:%x", sha256.Sum256(b))
	n := 0
	for _, a := range r.Assets {
		if a.Name == name && a.Digest == want {
			n++
		}
	}
	if n != 1 {
		return fmt.Errorf("missing or invalid GitHub asset digest: %s", name)
	}
	return nil
}
func (r release) download(name string, progress io.Writer) ([]byte, error) {
	prefix := "https://" + projectModule + "/releases/download/" + r.Tag + "/"
	sums, err := fetchRelease(prefix+"checksums.txt", 65536, nil)
	if err != nil {
		return nil, err
	}
	if err = r.verify("checksums.txt", sums); err != nil {
		return nil, err
	}
	if progress != nil {
		fmt.Fprintln(progress, "downloading", name)
	}
	archive, err := fetchRelease(prefix+name, 32<<20, progress)
	if err != nil {
		return nil, err
	}
	if err = r.verify(name, archive); err != nil {
		return nil, err
	}
	return checkedArchive(name, sums, archive)
}
func checkedArchive(name string, sums, archive []byte) ([]byte, error) {
	seen := 0
	for line := range strings.Lines(string(sums)) {
		f := strings.Fields(line)
		if len(f) == 2 && f[1] == name {
			seen++
			if f[0] != fmt.Sprintf("%x", sha256.Sum256(archive)) {
				return nil, errors.New("release checksum mismatch")
			}
		}
	}
	if seen != 1 {
		return nil, errors.New("missing or duplicate checksum")
	}
	z, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	defer z.Close()
	tr := tar.NewReader(io.LimitReader(z, 65<<20))
	var data []byte
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg || !slices.Contains([]string{"resume", "LICENSE", "THIRD_PARTY_LICENSES"}, h.Name) || h.Size > 48<<20 {
			return nil, errors.New("invalid release archive")
		}
		if h.Name == "resume" {
			if data != nil {
				return nil, errors.New("duplicate resume")
			}
			data, err = io.ReadAll(tr)
			if err != nil {
				return nil, err
			}
		}
	}
	if len(data) == 0 {
		return nil, errors.New("missing resume")
	}
	return data, nil
}

func verifyBinary(path, tag string) error {
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return err
	}
	if info.Path != projectModule || info.Main.Path != projectModule || info.Main.Version != tag || versionNumbers(tag) == nil {
		return errors.New("release module/version mismatch")
	}
	settings := map[string]string{}
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	if settings["GOOS"] != runtime.GOOS || settings["GOARCH"] != runtime.GOARCH {
		return errors.New("wrong release platform")
	}
	return nil
}

// Directories where the user, not a package manager, puts the binary.
func installDirs() []string {
	dirs := []string{home + "/.local/bin", home + "/bin", home + "/go/bin", os.Getenv("GOBIN")}
	for _, p := range filepath.SplitList(os.Getenv("GOPATH")) {
		dirs = append(dirs, p+"/bin")
	}
	return dirs
}
func managed(path string) error {
	// A trailing slash in PATH reaches os.Executable as "bin//resume".
	path = filepath.Clean(path)
	if !filepath.IsAbs(home) || !slices.ContainsFunc(installDirs(), func(dir string) bool {
		return filepath.IsAbs(dir) && path == filepath.Join(dir, "resume")
	}) {
		return fmt.Errorf("self-update does not manage %s; use your package manager, or install to ~/.local/bin/resume", path)
	}
	if real, e := filepath.EvalSymlinks(path); e != nil || real != path {
		return errors.New("refusing symlink installation")
	}
	for _, p := range []string{path, filepath.Dir(path), filepath.Dir(filepath.Dir(path))} {
		st, err := os.Stat(p)
		if err != nil {
			return err
		}
		if st.Mode().Perm()&0022 != 0 || int(st.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
			return errors.New("unsafe installation ownership or permissions")
		}
		if p == path && (!st.Mode().IsRegular() || st.Mode().Perm()&0200 == 0) {
			return errors.New("unmanaged installation")
		}
	}
	return nil
}

// Stage next to the live executable. The live name is always present, even
// between publishing the rollback link and the final atomic rename.
func replaceBinary(path, tag string, data []byte) error {
	dir := filepath.Dir(path)
	stage, err := os.MkdirTemp(dir, ".resume-update-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	next := stage + "/resume"
	f, err := os.OpenFile(next, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0755)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = verifyBinary(next, tag); err != nil {
		return err
	}
	if err = os.Link(path, stage+"/old"); err != nil {
		return err
	}
	if err = os.Rename(stage+"/old", path+".previous"); err != nil {
		return err
	}
	if err = os.Rename(next, path); err != nil {
		return err
	}
	if d, e := os.Open(dir); e == nil {
		defer d.Close()
		return d.Sync()
	}
	return nil
}
func update(args []string) error {
	if len(args) > 1 || len(args) == 1 && !slices.Contains([]string{"check", "rollback", "background"}, args[0]) {
		return errors.New("resume --update [check|rollback]")
	}
	op := first(append(slices.Clone(args), "install")...)
	path, err := os.Executable()
	if err != nil {
		return err
	}
	current := installedVersion()
	if op != "check" {
		if op == "background" && os.Getenv("RESUME_AUTO_UPDATE") != "1" {
			return errors.New("automatic updates disabled")
		}
		if err = managed(path); err != nil {
			return err
		}
		unlock, err := fileLock(path + ".update.lock")
		if err != nil {
			return err
		}
		defer unlock()
		if err = verifyBinary(path, current); err != nil {
			return err
		}
		if op == "rollback" {
			prev := path + ".previous"
			st, e := os.Lstat(prev)
			if e != nil {
				return e
			}
			if !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 || int(st.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
				return errors.New("unsafe backup")
			}
			b, e := buildinfo.ReadFile(prev)
			if e != nil {
				return e
			}
			if err = verifyBinary(prev, b.Main.Version); err != nil {
				return err
			}
			if e = os.Rename(prev, path); e == nil {
				fmt.Println("restored", b.Main.Version)
			}
			return e
		}
	}
	if op == "background" {
		if !updateDue() {
			return nil
		}
		if err = atomicJSON(cacheDir()+"update.json", map[string]string{"state": "checking"}); err != nil {
			return err
		}
	}
	var progress io.Writer
	if op == "install" && term.IsTerminal(int(os.Stdout.Fd())) && term.IsTerminal(int(os.Stderr.Fd())) && os.Getenv("TERM") != "dumb" {
		progress = os.Stderr
		fmt.Fprintln(progress, "checking for updates...")
	}
	raw, err := latestRelease()
	if err != nil {
		return err
	}
	var r release
	if json.Unmarshal(raw, &r) != nil || r.Draft || r.Prerelease || versionNumbers(r.Tag) == nil {
		return errors.New("invalid GitHub release")
	}
	fmt.Println("installed", current, "latest", r.Tag)
	if op == "background" {
		_ = atomicJSON(cacheDir()+"update.json", map[string]string{"latest": r.Tag})
	}
	if op == "check" {
		return nil
	}
	if slices.Compare(versionNumbers(r.Tag), versionNumbers(current)) <= 0 {
		fmt.Println("up to date")
		return nil
	}
	name, err := assetName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return err
	}
	data, err := r.download(name, progress)
	if err != nil {
		return err
	}
	if err = verifyBinary(path, current); err != nil {
		return err
	}
	if err = replaceBinary(path, r.Tag, data); err != nil {
		return err
	}
	fmt.Println("installed", r.Tag, "(resume --update rollback to restore)")
	return nil
}
func updateDue() bool {
	st, e := os.Stat(cacheDir() + "update.json")
	return errors.Is(e, os.ErrNotExist) || e == nil && time.Since(st.ModTime()) > 24*time.Hour
}
func backgroundUpdate() {
	if os.Getenv("RESUME_AUTO_UPDATE") != "1" || !updateDue() {
		return
	}
	path, err := os.Executable()
	if err != nil || managed(path) != nil || versionNumbers(installedVersion()) == nil {
		return
	}
	cmd := exec.Command(path, "--update", "background")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() == nil {
		cmd.Process.Release()
	}
}
