package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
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

func TestOtherMediaFormats(t *testing.T) {
	emptyHome(t)
	put(t, "grok/s/summary.json", `{"info":{"id":"s"}}`)
	put(t, "grok/s/updates.jsonl", `{"params":{"sessionId":"s","update":{"sessionUpdate":"user_message_chunk","content":{"type":"image","data":"Zg==","mimeType":"image/png"}}}}`)
	put(t, "vibe/s/meta.json", `{"session_id":"s"}`)
	put(t, "vibe/s/messages.jsonl", `{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,Zg=="}}]}`)
	put(t, "kimi/s/agents/main/wire.jsonl", `{"type":"context.append_message","message":{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,Zg=="}}]}}`)
	put(t, "copilot/s/events.jsonl", `{"type":"user.message","id":"m","data":{"attachments":[{"type":"blob","data":"Zg==","mimeType":"image/png"}]}}`)
	put(t, "vscode/s.json", `{"sessionId":"s","requests":[{"requestId":"m","variableData":{"variables":[{"kind":"image","mimeType":"image/png","value":{"data":"Zg=="}}]}}]}`)
	put(t, "fx/s/session.json", `{"id":"s"}`)
	put(t, "fx/s/events.jsonl", `{"payload":{"turn":{"user":{"images":[{"snapshot_path":"images/s.bin","snapshot_sha256":"Zg==","media_type":"image/png"}]}}}}`)
	putDB(t, "cursor/s/store.db", `CREATE TABLE blobs(data BLOB);INSERT INTO blobs VALUES('{"role":"user","content":[{"type":"image","data":"Zg=="}]}')`)
	putDB(t, "hermes.db", `CREATE TABLE messages(id,session_id,role,content); INSERT INTO messages VALUES('m','s','user',?1),('x','foreign','user',?1)`, "\x00json:"+`[{"type":"image_url","image_url":{"url":"data:image/png;base64,Zg=="}}]`)
	putDB(t, "crush.db", `CREATE TABLE messages(id,session_id,role,parts); INSERT INTO messages VALUES('m','s','user','[{"type":"binary","data":{"MIMEType":"image/png","Data":"Zg=="}}]')`)
	putDB(t, "open.db", `CREATE TABLE message(id,data); CREATE TABLE part(session_id,message_id,data);INSERT INTO message VALUES('m','{"role":"user"}'); INSERT INTO part VALUES ('s','m','{"type":"file","mime":"image/png","url":"data:image/png;base64,Zg=="}')`)
	field := func(n uint64, b []byte) []byte {
		return append(binary.AppendUvarint(binary.AppendUvarint(nil, n<<3|2), uint64(len(b))), b...)
	}
	putDB(t, ".gemini/antigravity-cli/conversations/s.db", `CREATE TABLE steps(idx,step_payload,step_type,status);INSERT INTO steps VALUES(3,?1,14,3)`, field(19, field(5, field(1, []byte("Zg==")))))
	for agent, file := range map[string]string{"grok": "grok/s/updates.jsonl", "kimi": "kimi/s/state.json", "vibe": "vibe/s/meta.json", "copilot": "copilot/s/events.jsonl", "copilot-vscode": "vscode/s.json", "fx": "fx/s/events.jsonl", "cursor": "cursor/s/store.db", "crush": "crush.db#s", "opencode": "open.db#s", "hermes": "hermes.db#s", "agy": ".gemini/antigravity-cli/conversations/s.db"} {
		t.Run(agent, func(t *testing.T) {
			n := 0
			err := readAttachments(context.Background(), unit{agent: agent, file: home + "/" + file}, func(a attachment, data string) {
				n++
				if a.Session != "s" || a.Message == "" || a.Source != "user" || !strings.HasSuffix(data, "Zg==") {
					t.Fatal(a, data)
				}
			})
			if n != 1 || err != nil {
				t.Fatal(n, err)
			}
		})
	}
}

func TestOptInVisionCLI(t *testing.T) {
	w := newWorld(t)
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 10, 10))); err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString(buf.Bytes())
	w.write(w.home+"/.claude/projects/x/"+id(34)+".jsonl", jsonl(M{"type": "user", "sessionId": id(34), "uuid": "a", "message": M{"content": []M{{"type": "image", "source": M{"data": b64}}, {"type": "image", "source": M{"data": b64}}}}}))
	bin := w.home + "/mock/curl"
	w.write(bin, `#!/bin/sh
for last do :;done
cat >>"$HOME/payload"
echo "$last" >>"$HOME/log"
case "$last" in
http://127.0.0.1:11434/api/generate) echo '{"response":"red cube"}';;
http://127.0.0.1:11434/api/embed) echo '{"embeddings":[[1,0]]}';;
*) exit 1;;
esac
`)
	if err := os.Chmod(bin, 0700); err != nil {
		t.Fatal(err)
	}
	w.env = append(w.env, "PATH="+w.home+"/mock:/bin:/usr/bin")
	args := []string{"--images", "--json", "--session", id(34)}
	if got := w.run(args...); got.code != 0 || strings.Count(got.stdout, `"available":true`) != 2 {
		t.Fatal(got)
	}
	if _, e := os.Stat(w.home + "/log"); !os.IsNotExist(e) {
		t.Fatal("implicit request")
	}
	res := w.run(append(args, "--describe", "--semantic", "block")...)
	if res.code != 0 || strings.Count(res.stdout, `"similarity":1`) != 2 || strings.Contains(res.stdout, b64) {
		t.Fatal(res)
	}
	got := w.run(append(args, "cube")...)
	if strings.Count(got.stdout, `"description":"red cube"`) != 2 {
		t.Fatal(got)
	}
	l, _ := os.ReadFile(w.home + "/log")
	if strings.Count(string(l), "generate") != 1 || strings.Count(string(l), "embed") != 2 {
		t.Fatal(string(l))
	}
	raw, _ := os.ReadFile(w.home + "/payload")
	if !bytes.Contains(raw, []byte(localGemma)) || !bytes.Contains(raw, []byte("embeddinggemma")) || bytes.Count(raw, []byte(b64)) != 1 {
		t.Fatal("invalid local request")
	}
}
