package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChoiceEvidence(t *testing.T) {
	prev := jevURL
	t.Cleanup(func() { jevURL = prev })
	t.Setenv("RESUME_JEV_EVIDENCE", "1")
	for _, key := range []string{"s0_hit", "s0_invented", "s1_hit", "none"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			if !bytes.Contains(data, []byte("s0_hit")) || bytes.Contains(data, []byte("private-tool")) {
				t.Error(string(data))
			}
			io.WriteString(w, `{"answers":{"pick":{"probabilities":{"s0":0.9,"s1":0.1}},"support":{"choice":"`+key+`"}}}`)
		}))
		jevURL = srv.URL
		s := &session{prompts: "login problem here", calls: "private-tool"}
		list := []*session{s, {title: "something else"}}
		if err := rerank(t.Context(), "login problem", list); err != nil {
			t.Fatal(err)
		}
		srv.Close()
		if (list[0].evidence != "") == (key != "s0_hit") || s.probability != nil {
			t.Fatal(key, list[0].semanticNote())
		}
	}
}
func TestBadgesAndGraphemes(t *testing.T) {
	seen := map[string]bool{}
	for _, a := range agents {
		b := badges[a.name]
		if b.plain == "" || seen[b.plain] || seen[b.glyph] || width(b.glyph) > 2 {
			t.Fatal(a.name, b)
		}
		seen[b.plain] = true
		seen[b.glyph] = true
	}
	if width("你好👩‍💻é") != 7 {
		t.Fatal(width("你好👩‍💻é"))
	}
	r := &cells{theme: theme{mono: true}}
	r.put(hot, "👩‍💻A\u202e", 3)
	if strings.Contains(r.String(), "38;5") || strings.Contains(r.String(), "\u202e") {
		t.Fatal(r.String())
	}
}
func TestFuzzyFromIndex(t *testing.T) {
	b := newBuilder(&bytes.Buffer{})
	for i := range 12 {
		s := &session{id: id(i), title: "misc", prompts: "unrelated"}
		if i < 3 {
			s.prompts = "Console Login screen"
		}
		b.add(s, 1, false, []chunk{{true, s.prompts}})
	}
	x, _ := fakeIndex(finished(b))
	out := x.search(query{text: "logni"}, 5)
	if len(out) == 0 {
		t.Fatal("no fuzzy results")
	}
	got := out[0].corrections()
	if len(got) != 1 || got[0].typed != "logni" || got[0].word != "Login" {
		t.Fatal(got)
	}
}
