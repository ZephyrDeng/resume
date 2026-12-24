package main

import (
	"os"
	"strings"
	"testing"
)

func TestSavedRefresh(t *testing.T) {
	w := newWorld(t)
	w.equal(w.run("--saved", "save", "login", "branch:main", "agent:claude").code, 0)
	w.equal(w.run("--saved", "save", "login", "secret").code, 1)
	w.match(w.run("--saved", "run", "login", "--json").stdout, id(1))
	w.claude(11, w.repo, "新增标题", "main", "", "cli")
	w.match(w.run("--saved", "run", "login", "--json").stdout, id(11))
	w.equal(w.run("--saved", "edit", "login", "date:today").code, 0)
	data, err := os.ReadFile(w.home + "/.local/share/resume/searches.json")
	if err != nil || !strings.Contains(string(data), "date:today") || strings.Contains(string(data), "新增标题") {
		t.Fatal(err, string(data))
	}
	w.equal(w.run("--saved", "delete", "login").code, 0)
	w.equal(w.run("--saved", "list").stdout, "")
}
