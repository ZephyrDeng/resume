package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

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
