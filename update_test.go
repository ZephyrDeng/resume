package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFetchReleaseProgress(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/curl", []byte(`#!/bin/sh
case " $* " in
  *" --progress-bar "*) printf '### 50%%\r###### 100%%\n' >&2 ;;
  *" -sS "*) ;;
  *) exit 1 ;;
esac
printf 'archive'
`), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	const url = "https://example.test/resume.tar.gz"
	var progress bytes.Buffer
	data, err := fetchRelease(url, 7, &progress)
	if err != nil || string(data) != "archive" || progress.String() != "### 50%\r###### 100%\n" {
		t.Fatalf("data=%q progress=%q err=%v", data, progress.String(), err)
	}
	if data, err = fetchRelease(url, 7, nil); err != nil || string(data) != "archive" {
		t.Fatalf("quiet download: data=%q err=%v", data, err)
	}
	if _, err = fetchRelease(url, 6, &progress); err == nil {
		t.Fatal("accepted oversized download")
	}
}

func TestLatestReleaseFallback(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	script := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(dir+"/"+name, []byte("#!/bin/sh\n"+body), 0755); err != nil {
			t.Fatal(err)
		}
	}
	curl := func(remaining int) {
		script("curl", fmt.Sprintf(`case "$*" in
  *rate_limit) echo '{"resources":{"core":{"limit":60,"remaining":%d,"reset":1798428897}}}' ;;
  *) exit 56 ;;
esac
`, remaining))
	}
	reset := time.Unix(1798428897, 0).Format("15:04")

	curl(0)
	if _, err := latestRelease(); err == nil || !strings.Contains(err.Error(), "resets at "+reset) {
		t.Fatal("no gh:", err)
	}
	script("gh", "exit 4\n")
	if _, err := latestRelease(); err == nil || !strings.Contains(err.Error(), "resets at "+reset) {
		t.Fatal("logged out:", err)
	}
	curl(9)
	if _, err := latestRelease(); err == nil || !strings.Contains(err.Error(), "exit status 56") {
		t.Fatal("other failure:", err)
	}
	t.Setenv("CLICOLOR_FORCE", "1")
	script("gh", `[ "$CLICOLOR_FORCE$*" = "0api --hostname github.com `+latestPath+`" ] && printf gh`)
	if raw, err := latestRelease(); err != nil || string(raw) != "gh" {
		t.Fatalf("gh: %q %v", raw, err)
	}
	script("curl", "printf curl")
	if raw, err := latestRelease(); err != nil || string(raw) != "curl" {
		t.Fatalf("anonymous first: %q %v", raw, err)
	}
}

func TestReleaseIntegrity(t *testing.T) {
	for _, c := range [][]string{{"linux", "amd64", "Linux_x86_64"}, {"linux", "arm64", "Linux_aarch64"}, {"darwin", "amd64", "Darwin_x86_64"}, {"darwin", "arm64", "Darwin_arm64"}} {
		a, e := assetName(c[0], c[1])
		if e != nil || a != "resume_"+c[2]+".tar.gz" {
			t.Fatal(a, e)
		}
	}
	if versionNumbers("v1.2.3-alpha") != nil || slices.Compare(versionNumbers("v1.10.2"), versionNumbers("v1.9.4")) <= 0 {
		t.Fatal("version")
	}
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "resume", Mode: 0755, Size: 3})
	tw.Write([]byte("abc"))
	tw.Close()
	gz.Close()
	sum := fmt.Sprintf("%x  asset\n", sha256.Sum256(b.Bytes()))
	if data, e := checkedArchive("asset", []byte(sum), b.Bytes()); e != nil || string(data) != "abc" {
		t.Fatal(e)
	}
	for _, bad := range []string{sum + sum, "00  asset", strings.TrimSpace(sum) + "x"} {
		if _, e := checkedArchive("asset", []byte(bad), b.Bytes()); e == nil {
			t.Fatal(bad)
		}
	}
	if _, e := checkedArchive("asset", []byte(sum), b.Bytes()[:5]); e == nil {
		t.Fatal("short download")
	}
}
func TestManagedPaths(t *testing.T) {
	emptyHome(t)
	real, e := filepath.EvalSymlinks(home) // macOS temp dirs sit behind a /var symlink
	if e != nil {
		t.Fatal(e)
	}
	home = real
	t.Setenv("GOBIN", home+"/gobin")
	t.Setenv("GOPATH", home+"/a:"+home+"/b")
	for _, dir := range []string{".local/bin", "bin", "go/bin", "gobin", "a/bin", "b/bin"} {
		put(t, dir+"/resume", "x")
		for _, path := range []string{home + "/" + dir + "/resume", home + "/" + dir + "//resume"} {
			if e := managed(path); e != nil {
				t.Fatal(path, e)
			}
		}
	}
	put(t, "Cellar/bin/resume", "x")
	if e := managed(home + "/Cellar/bin/resume"); e == nil || !strings.Contains(e.Error(), "/Cellar/bin/resume") {
		t.Fatal("package path", e)
	}
	if e := os.Remove(home + "/bin/resume"); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(home+"/Cellar/bin/resume", home+"/bin/resume"); e != nil {
		t.Fatal(e)
	}
	if managed(home+"/bin/resume") == nil {
		t.Fatal("symlink")
	}
}
func TestUnsafeUpdate(t *testing.T) {
	emptyHome(t)
	path := home + "/.local/bin/resume"
	put(t, ".local/bin/resume", "old")
	if managed(path+".other") == nil {
		t.Fatal("package path")
	}
	unlock, e := fileLock(path + ".lock")
	if e != nil {
		t.Fatal(e)
	}
	defer unlock()
	if _, e := fileLock(path + ".lock"); e == nil {
		t.Fatal("parallel update")
	}
	if replaceBinary(path, "v0.3.0", []byte("bad")) == nil {
		t.Fatal("invalid binary")
	}
	b, _ := os.ReadFile(path)
	if string(b) != "old" {
		t.Fatal("lost original")
	}
	if !updateDue() {
		t.Fatal("cold")
	}
	if atomicJSON(cacheDir()+"update.json", "v1.0.0") != nil || updateDue() {
		t.Fatal("recent check")
	}
}
