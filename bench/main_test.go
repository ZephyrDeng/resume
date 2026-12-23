package main

import (
	"regexp"
	"testing"
)

func Test计分和基线(t *testing.T) {
	if !regexp.MustCompile("^" + uuid + "$").MatchString(toUUID("x")) {
		t.Error(toUUID("x"))
	}
	b := newBM25(map[string]string{"a": "the cat sat", "b": "the dog ran home", "c": "the dog and the cat"})
	got := b.search("dog home", nil)
	if len(got) != 2 || got[0] != toUUID("b") || got[1] != toUUID("c") {
		t.Error(got)
	}
	if got := b.search("dog home", []string{"a", "c"}); len(got) != 1 || got[0] != toUUID("c") {
		t.Error(got)
	}
	if q := b.rarest("Is the dog at home?", 2); q != "dog home" {
		t.Error(q)
	}
	var s score
	s.add(question{Answers: []string{"b", "c"}}, got)
	s.add(question{Answers: []string{"b", "a"}}, got)
	s.add(question{Answers: []string{"a"}}, got)
	if (s != score{3, 2, 2, 2, 1}) {
		t.Errorf("%+v", s)
	}
}
