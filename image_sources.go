package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/klauspost/compress/zstd"
)

// Only formats with an explicit media discriminator and a session binding.
// No scraping arbitrary transcript text, Markdown links or terminal output.
var imageReaders = map[string]bool{"fx": true, "agy": true, "claude": true, "pi": true, "codex": true, "copilot": true, "grok": true, "kimi": true, "vibe": true, "cursor": true, "crush": true, "opencode": true, "hermes": true, "copilot-vscode": true}

type emitAttachment func(attachment, string)
type object = map[string]any

func get(m object, key string) string   { v, _ := m[key].(string); return v }
func child(m object, key string) object { v, _ := m[key].(map[string]any); return v }
func array(v any) []any                 { a, _ := v.([]any); return a }
func isPicturePath(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".heic", ".avif", ".bmp":
		return true
	}
	return false
}

func imageParts(r attachment, raw any, cwd string, emit emitAttachment) {
	for _, v := range array(raw) {
		m, _ := v.(object)
		typ := get(m, "type")
		if typ == "tool_result" && r.Source == "user" {
			t := r
			t.Source = "tool"
			imageParts(t, m["content"], cwd, emit)
			continue
		}
		ref := r
		data := first(get(m, "data"), get(child(m, "source"), "data"))
		link := first(get(m, "image_url"), get(child(m, "image_url"), "url"), get(m, "url"), get(m, "path"), get(child(m, "source"), "url"), get(child(m, "source"), "path"))
		mime := first(get(m, "mimeType"), get(m, "mime_type"), get(m, "mime"), get(child(m, "source"), "media_type"))
		switch typ {
		case "input_image", "image", "image_url", "output_image", "local_image", "localImage":
		case "file", "blob", "binary":
			if !strings.HasPrefix(mime, "image/") && !isPicturePath(link) {
				continue
			}
		default:
			continue
		}
		ref.MIME = mime
		ref.Kind = "reference"
		if data != "" {
			ref.Kind = "inline"
		} else if strings.HasPrefix(link, "data:image/") {
			data = link
		} else if link != "" {
			if u, err := url.Parse(link); err == nil && u.Scheme == "file" && u.Host == "" {
				link = u.Path
			}
			if !filepath.IsAbs(link) && !strings.Contains(link, "://") && filepath.IsAbs(cwd) {
				link = filepath.Join(cwd, link)
			}
			ref.Path = link
		}
		emit(ref, data)
	}
}

func readAttachments(ctx context.Context, u unit, emit emitAttachment) error {
	file := u.file
	sid, cwd := "", ""
	switch u.agent {
	case "agy":
		return agyPictures(ctx, u.file, emit)
	case "fx":
		var info struct {
			ID    string
			Child bool `json:"subagent_child"`
		}
		if err := readJSON(filepath.Dir(file)+"/session.json", &info); err != nil {
			return err
		}
		if info.Child {
			return nil
		}
		sid = first(info.ID, filepath.Base(filepath.Dir(file)))
	case "crush", "cursor", "opencode", "hermes":
		return dbPictures(ctx, u, emit)
	case "copilot-vscode":
		return vscodePictures(file, emit)
	case "claude":
		sid = strings.TrimSuffix(strings.TrimSuffix(filepath.Base(file), ".zst"), ".jsonl")
	case "grok":
		var meta struct {
			Info   struct{ ID, Cwd string }
			Hidden bool
		}
		if err := readJSON(filepath.Dir(file)+"/summary.json", &meta); err != nil {
			return err
		}
		if meta.Hidden {
			return nil
		}
		sid, cwd = first(meta.Info.ID, filepath.Base(filepath.Dir(file))), meta.Info.Cwd
	case "copilot":
		sid = filepath.Base(filepath.Dir(file))
		if filepath.Dir(file) == copilotDir() {
			sid = strings.TrimSuffix(filepath.Base(file), ".jsonl")
		}
	case "kimi":
		dir := filepath.Dir(file)
		if filepath.Base(dir) == "session-meta" {
			dir = filepath.Dir(dir)
		}
		sid = filepath.Base(dir)
		file = dir + "/agents/main/wire.jsonl"
	case "vibe":
		if filepath.Base(file) == "CURRENT" {
			return nil
		}
		var info struct {
			SessionID   string `json:"session_id"`
			Environment struct {
				Dir string `json:"working_directory"`
			}
		}
		if err := readJSON(file, &info); err != nil {
			return err
		}
		sid, cwd = first(info.SessionID, filepath.Base(filepath.Dir(file))), info.Environment.Dir
		file = filepath.Dir(file) + "/messages.jsonl"
	}
	f, e := os.Open(file)
	if e != nil {
		return e
	}
	defer f.Close()
	var in io.Reader = f
	if strings.HasSuffix(file, ".zst") {
		z, e := zstd.NewReader(f, zstd.WithDecoderMaxMemory(64<<20), zstd.WithDecoderConcurrency(1))
		if e != nil {
			return e
		}
		defer z.Close()
		in = z
	}
	scan := bufio.NewScanner(in)
	scan.Buffer(make([]byte, 8192), 16<<20)
	for line := 1; scan.Scan(); line++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		b := scan.Bytes()
		if !bytes.Contains(b, []byte("image")) && !bytes.Contains(b, []byte("attachments")) && !((u.agent == "pi" || u.agent == "codex" || u.agent == "copilot") && bytes.Contains(b, []byte("session"))) {
			continue
		}
		var row object
		if json.Unmarshal(b, &row) != nil {
			continue
		}
		typ := get(row, "type")
		msg := child(row, "message")
		r := attachment{File: file, Session: sid, Position: line, Source: "user", Message: first(get(row, "uuid"), get(row, "id"), get(msg, "id"), fmt.Sprintf("line:%d", line))}
		switch u.agent {
		case "fx":
			user := child(child(child(row, "payload"), "turn"), "user")
			if user == nil {
				user = child(child(row, "event"), "user")
			}
			for _, item := range array(user["images"]) {
				m, _ := item.(object)
				snap := get(m, "snapshot_path")
				a := r
				a.Kind = "reference"
				a.MIME = get(m, "media_type")
				if filepath.Dir(snap) == "images" && strings.HasSuffix(snap, ".bin") && filepath.Clean(snap) == snap {
					a.Kind = "path"
					a.Path = filepath.Join(filepath.Dir(file), snap)
					emit(a, get(m, "snapshot_sha256"))
				} else {
					emit(a, "")
				}
			}
		case "claude":
			if typ != "user" || get(row, "sessionId") != sid || row["isSidechain"] == true || row["isMeta"] == true {
				continue
			}
			imageParts(r, msg["content"], get(row, "cwd"), emit)
		case "pi":
			if typ == "session" {
				sid, cwd = get(row, "id"), get(row, "cwd")
				continue
			}
			if typ != "message" {
				continue
			}
			switch get(msg, "role") {
			case "user":
			case "toolResult":
				r.Source = "tool"
			default:
				continue
			}
			imageParts(r, msg["content"], cwd, emit)
		case "codex":
			p := child(row, "payload")
			if typ == "session_meta" {
				sid, cwd = get(p, "id"), get(p, "cwd")
				continue
			}
			r.Message = first(get(p, "id"), get(p, "call_id"), r.Message)
			switch {
			case typ == "response_item" && get(p, "type") == "message" && get(p, "role") == "user":
				imageParts(r, p["content"], cwd, emit)
			case typ == "response_item" && get(p, "type") == "function_call_output":
				r.Source = "tool"
				imageParts(r, p["output"], cwd, emit)
			case typ == "event_msg" && get(p, "type") == "user_message":
				for _, key := range []string{"images", "local_images"} {
					for _, v := range array(p[key]) {
						if path, ok := v.(string); ok {
							imageParts(r, []any{object{"type": "input_image", "image_url": path}}, cwd, emit)
						}
					}
				}
			}
		case "grok":
			p := child(child(row, "params"), "update")
			if get(p, "sessionUpdate") == "user_message_chunk" && child(p, "_meta")["hideFromScrollback"] != true && first(get(child(row, "params"), "sessionId"), sid) == sid {
				imageParts(r, []any{p["content"]}, cwd, emit)
			}
		case "copilot":
			d := child(row, "data")
			if typ == "session.start" {
				sid = first(get(d, "sessionId"), sid)
				cwd = get(child(d, "context"), "cwd")
			}
			if typ == "user.message" && get(d, "agentId")+get(row, "agentId")+get(d, "parentToolCallId") == "" {
				imageParts(r, d["attachments"], cwd, emit)
			}
		case "kimi", "vibe":
			if u.agent == "kimi" && typ != "context.append_message" {
				continue
			}
			if u.agent == "vibe" {
				msg = row
			}
			switch get(msg, "role") {
			case "user":
			case "tool":
				r.Source = "tool"
			default:
				continue
			}
			imageParts(r, msg["content"], cwd, emit)
		}
	}
	return scan.Err()
}

func dbPictures(ctx context.Context, u unit, emit emitAttachment) error {
	file, sid := u.file, ""
	if i := strings.LastIndexByte(file, '#'); i >= 0 && u.agent != "cursor" {
		file, sid = file[:i], file[i+1:]
	}
	if u.agent == "cursor" {
		sid = filepath.Base(filepath.Dir(file))
	}
	if sid == "" {
		return nil
	}
	db, err := openDB(file)
	if err != nil {
		return err
	}
	defer db.Close()
	var sql string
	args := []any{sid}
	switch u.agent {
	case "cursor":
		sql = "SELECT rowid,'',data FROM blobs WHERE length(data)<16777216 AND instr(data,'image')"
		args = nil
	case "crush":
		sql = "SELECT id,role,parts FROM messages WHERE session_id=? AND length(parts)<16777216 AND instr(parts,'image')"
	case "hermes":
		sql = "SELECT id,role,content FROM messages WHERE session_id=? AND length(content)<16777216 AND instr(content,'image')"
	case "opencode":
		var n int
		if db.QueryRow("SELECT count(*) FROM session_v2 WHERE id=?", sid).Scan(&n) == nil && n > 0 {
			sql = "SELECT seq,type,data FROM session_message WHERE session_id=? AND length(data)<16777216 AND instr(data,'image')"
		} else {
			sql = "SELECT p.message_id,json_extract(m.data,'$.role'),p.data FROM part p JOIN message m ON m.id=p.message_id WHERE p.session_id=? AND length(p.data)<16777216 AND instr(p.data,'image')"
		}
	}
	rows, err := db.QueryContext(ctx, sql, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var mid, role string
		var data []byte
		if err := rows.Scan(&mid, &role, &data); err != nil {
			return err
		}
		var raw any
		if u.agent == "hermes" {
			data = bytes.TrimPrefix(data, []byte("\x00json:"))
		}
		if json.Unmarshal(data, &raw) != nil {
			continue
		}
		if m, ok := raw.(object); ok {
			if role == "" {
				role = get(m, "role")
			}
			if get(m, "type") == "file" {
				raw = []any{m}
			} else if get(m, "type") == "tool" {
				role = "tool"
				raw = child(m, "state")["attachments"]
			} else {
				raw = m["content"]
			}
		}
		if role != "user" && role != "tool" {
			continue
		}
		if u.agent == "crush" {
			var parts []any
			for _, item := range array(raw) {
				m, _ := item.(object)
				d := child(m, "data")
				if d == nil {
					continue
				}
				parts = append(parts, object{"type": get(m, "type"), "mime": get(d, "MIMEType"), "data": get(d, "Data"), "url": get(d, "url"), "path": get(d, "Path")})
			}
			raw = parts
		}
		imageParts(attachment{Session: sid, Source: role, Message: mid, File: u.file}, raw, "", emit)
	}
	return rows.Err()
}

func vscodePictures(file string, emit emitAttachment) error {
	st, e := os.Stat(file)
	if e != nil {
		return e
	}
	if st.Size() > 16<<20 {
		return errors.New("oversized VS Code session")
	}
	b, e := os.ReadFile(file)
	if e != nil {
		return e
	}
	if strings.HasSuffix(file, ".jsonl") {
		b, e = replay(b)
		if e != nil {
			return e
		}
	}
	var row object
	if err := json.Unmarshal(b, &row); err != nil {
		return err
	}
	for i, v := range array(row["requests"]) {
		req, _ := v.(object)
		for _, item := range array(child(req, "variableData")["variables"]) {
			a, _ := item.(object)
			if get(a, "kind") != "image" {
				continue
			}
			ref := attachment{Session: first(get(row, "sessionId"), strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))), Source: "user", Message: first(get(req, "requestId"), strconv.Itoa(i)), File: file, Position: i + 1}
			imageParts(ref, []any{object{"type": "image", "mime": get(a, "mimeType"), "path": get(child(a, "value"), "fsPath"), "data": get(child(a, "value"), "data")}}, "", emit)
		}
	}
	return nil
}

func agyPictures(ctx context.Context, file string, emit emitAttachment) error {
	sid := agyID(file)
	path := agyDir() + "/conversations/" + sid + ".db"
	if !exists(path) {
		return nil
	}
	db, err := openDB(path)
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, "SELECT idx, step_payload FROM steps WHERE step_type=14 AND status IN (0,3) AND length(step_payload)<16777216")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var idx int
		var data []byte
		if err = rows.Scan(&idx, &data); err != nil {
			return err
		}
		for picture := range protoValues(protoField(data, 19), 5) {
			emit(attachment{File: path, Session: sid, Message: fmt.Sprintf("step:%d", idx), Position: idx, Source: "user", Kind: "inline", MIME: string(protoField(picture, 2))}, string(protoField(picture, 1)))
		}
	}
	return rows.Err()
}
