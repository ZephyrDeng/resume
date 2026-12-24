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
	marks := map[string]string{"codex": ">_ codex", "pi": "\u286f\u28a3 pi"}
	for _, a := range agents {
		b, ok := badges[a.name]
		want := first(marks[a.name], a.name)
		if !ok || (theme{}).badge(a.name) != want || width(b.glyph) > 2 || b.light == 0 {
			t.Fatal(a.name)
		}
		plain := (theme{ascii: true}).badge(a.name)
		if plain != a.name && plain != ">_ codex" {
			t.Fatal(plain)
		}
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

func TestDenseLiteralPage(t *testing.T) {
	b := newBuilder(&bytes.Buffer{})
	for i := range 50 {
		s := &session{id: id(i), title: "Login", t: int64(i), prompts: "login"}
		b.add(s, 1, false, []chunk{{true, s.prompts}})
	}
	x, _ := fakeIndex(finished(b))
	for _, input := range []string{"login", "logi"} {
		q := query{text: input}
		full := x.searchMode(q, 100, false)
		small := x.search(q, 10)
		if len(small) != 10 {
			t.Fatal(len(small))
		}
		for i, s := range small {
			if full[i].id != s.id {
				t.Fatal(i, s.id, full[i].id)
			}
		}
	}
}
