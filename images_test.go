package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"strings"
	"testing"
)

func TestAttachmentSources(t *testing.T) {
	w := newWorld(t)
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString(buf.Bytes())
	w.write(w.home+"/.pi/agent/sessions/p/attached.jsonl", jsonl(M{"type": "session", "id": id(12), "cwd": w.home},
		M{"type": "message", "id": "m2", "message": M{"role": "toolResult", "content": []M{{"type": "image", "data": b64, "mimeType": "image/png"}}}}))
	w.write(w.home+"/.claude/projects/p/"+id(13)+".jsonl", jsonl(M{"type": "user", "sessionId": id(13), "uuid": "m1", "message": M{"content": []M{{"type": "image", "source": M{"type": "base64", "data": b64}}}}}))
	w.write(w.home+"/.codex/sessions/c.jsonl", jsonl(M{"type": "session_meta", "payload": M{"id": id(14), "cwd": w.home}},
		M{"type": "response_item", "payload": M{"id": "m3", "type": "message", "role": "user", "content": []M{
			{"type": "input_image", "image_url": "data:image/png;base64," + b64}, {"type": "input_image", "image_url": "https://invalid.example/private?token=a"},
			{"type": "local_image", "path": "missing.png"}}}}))
	getRefs := func() []attachment {
		r := w.run("--images", "--json")
		var a []attachment
		if json.Unmarshal([]byte(r.stdout), &a) != nil || len(a) != 5 || strings.Contains(r.stdout, b64) || strings.Contains(r.stdout, "token=a") {
			t.Fatal(r.stdout, r.stderr)
		}
		return a
	}
	hashes := map[string]int{}
	found := map[string]bool{}
	for _, a := range getRefs() {
		if a.Available {
			hashes[a.Hash]++
			found[a.Message] = true
			if a.MIME != "image/png" || a.Session == "" || a.Message == "m2" && a.Source != "tool" {
				t.Fatal(a)
			}
		} else if a.Hash != "" || a.Reason == "" {
			t.Fatal(a)
		}
	}
	if len(hashes) != 1 || len(found) != 3 {
		t.Fatal(hashes, found)
	}
	w.write(w.home+"/missing.png", buf.String())
	for _, a := range getRefs() {
		if a.Kind == "path" && !a.Available {
			t.Fatal("stale placeholder", a)
		}
	}
	if _, err := os.Stat(w.home + "/.cache/resume/index.json"); !os.IsNotExist(err) {
		t.Fatal("opened text index")
	}
}
func TestImageBoundsAndDistance(t *testing.T) {
	if safeDimensions(image.Config{Width: 20000, Height: 30000}) {
		t.Fatal("oversize")
	}
	a := picture{DHash: 1}
	b := picture{DHash: 2}
	if a.similarity(a) != 1 || a.similarity(b) >= 1 || cosine([]float64{1}, []float64{1}) != 1 {
		t.Fatal("similarity")
	}
}
