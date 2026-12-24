package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTabSuggestionsCLI(t *testing.T) {
	w := newWorld(t)
	w.env = append(w.env, "RESUME_SUGGEST=", "NO_COLOR=1", "RESUME_ASCII=1")
	w.equal(w.run("--saved", "save", "testfav", "agent:pi", "登录").code, 0)
	out := w.pick("testf", until+"联想", "\x19", until+"Tab 接受", until+"agent:pi 登录", "\t", until+id(4), "\x1b")
	if strings.Contains(out, "38;5;") || strings.Contains(out, "48;5;") {
		t.Fatal("NO_COLOR")
	}
}
func TestSuggestionPrivacy(t *testing.T) {
	emptyHome(t)
	if err := saved([]string{"save", "private", "login private-branch"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(localSuggestions(t.Context(), nil, "log"), "login private-branch") {
		t.Fatal("favorite missing")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "private") {
			t.Error("favorite sent")
		}
		io.WriteString(w, `{"answers":{"completion":{"choice":"c0"}}}`)
	}))
	defer srv.Close()
	old := jevURL
	jevURL = srv.URL
	t.Cleanup(func() { jevURL = old })
	if got, e := modelSuggestions(t.Context(), "jev", "log"); e != nil || got[0] != "login failure" {
		t.Fatal(got, e)
	}
	d := t.TempDir()
	if err := os.WriteFile(d+"/curl", []byte(`#!/bin/sh
cat >/dev/null
echo '{"response":"{\\"queries\\":[\\"login fix\\",\\"unrelated\\"]}"}'
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", d+":/bin:/usr/bin")
	if got, e := modelSuggestions(t.Context(), "gemma4", "log"); e != nil || !slices.Equal(got, []string{"login fix"}) {
		t.Fatal(got, e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Nanosecond)
	defer cancel()
	<-ctx.Done()
	if _, e := modelSuggestions(ctx, "gemma4", "log"); e == nil {
		t.Fatal("not cancelled")
	}
}
