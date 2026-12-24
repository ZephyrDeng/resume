package main

import "fmt"

// The override, ID and proposed name always travel in argv.
func macTabs(app, id, old, title string) (string, error) {
	if app == "iterm2" {
		raw, err := command("python3", "-I", "-c", itermScript, id, old, title)
		if err != nil {
			return "", fmt.Errorf("iTerm2 needs its authorized Python API and iterm2 module: %w", err)
		}
		return raw, nil
	}
	code := terminalScript
	if app == "ghostty" {
		code = ghostScript
	}
	raw, err := command("osascript", "-e", code, id, old, title)
	if err != nil {
		return "", fmt.Errorf("%s automation or title override unavailable: %w", app, err)
	}
	return raw, nil
}

const itermScript = `import iterm2, sys, json
async def main(connection):
    app = await iterm2.async_get_app(connection)
    rows = []
    for w in app.windows:
        for tab in w.tabs:
            uid = str(tab.tab_id)
            old = await tab.async_get_variable("titleOverride") or ""
            if sys.argv[1] == uid:
                if old != sys.argv[2]:
                    raise RuntimeError("title changed")
                await tab.async_set_title(sys.argv[3])
                return
            for s in tab.sessions:
                rows.append(dict(ID=uid, Pane=s.session_id, TTY=await s.async_get_variable("tty"), Title=old, Auto=not old))
    if sys.argv[1]:
        raise RuntimeError("missing tab")
    print(json.dumps(rows))
iterm2.run_until_complete(main)`

const terminalScript = `on run argv
if application "Terminal" is not running then error "Terminal not running"
set buf to ""
set delim to ASCII character 9
tell application "Terminal"
 repeat with w in windows
  repeat with t in tabs of w
   set device to tty of t
   set uid to (id of w as text) & ":" & device
   set prev to custom title of t
   if prev is missing value then set prev to ""
   if uid is item 1 of argv then
    if prev is not item 2 of argv then error "title changed"
    set custom title of t to item 3 of argv
    return
   end if
   set buf to buf & uid & delim & device & delim & prev & delim & "." & linefeed
  end repeat
 end repeat
end tell
if item 1 of argv is not "" then error "missing tab"
return buf
end run`

const ghostScript = `on run argv
if application "Ghostty" is not running then error "Ghostty not running"
set buf to ""
set delim to ASCII character 9
tell application "Ghostty"
 repeat with t in terminals
  set uid to id of t as text
  set prev to name override of t
  if prev is missing value then set prev to ""
  if uid is item 1 of argv then
   if prev is not item 2 of argv then error "title changed"
   set name override of t to item 3 of argv
   return
  end if
  set buf to buf & uid & delim & (tty of t) & delim & prev & delim & "." & linefeed
 end repeat
end tell
if item 1 of argv is not "" then error "missing terminal"
return buf
end run`
