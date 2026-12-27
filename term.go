package main

import (
	"bytes"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rivo/uniseg"
	"golang.org/x/term"
)

// 直接和终端打交道：读按键和鼠标，只重画变了的行

type event struct {
	key  string // 普通字和粘贴是 "text"，其余是 up、enter、ctrl-o、alt-up、click、wheel-up…
	text string
	x, y int // 鼠标位置，从 0 起
}

type screen struct {
	theme
	queryIcons, kitty bool
	w, h              int
	last              []string
	old               *term.State
	events            chan event
	resize            chan os.Signal
}

func openScreen() (*screen, error) {
	old, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		return nil, err
	}
	s := &screen{theme: terminalTheme(), old: old, events: make(chan event, 256), resize: make(chan os.Signal, 1)}
	signal.Notify(s.resize, syscall.SIGWINCH, syscall.SIGTERM, syscall.SIGHUP)
	// 备用屏幕、关掉自动换行、括号粘贴、鼠标；最后问一句背景色，好决定用深色还是浅色
	os.Stdout.WriteString("\x1b[?1049h\x1b[?7l\x1b[?2004h\x1b[?1000h\x1b[?1006h\x1b]11;?\x1b\\")
	s.size()
	s.startIcons()
	go s.read()
	return s, nil
}

func (s *screen) size() {
	if s.w, s.h, _ = term.GetSize(int(os.Stdout.Fd())); s.w < 1 || s.h < 1 {
		s.w, s.h = 80, 24
	}
	s.last = nil
}

func (s *screen) close() {
	signal.Stop(s.resize)
	os.Stdout.WriteString("\x1b[0m\x1b[?1006l\x1b[?1000l\x1b[?2004l\x1b[?7h\x1b[?25h\x1b[?1049l")
	term.Restore(int(os.Stdin.Fd()), s.old)
}

func (s *screen) draw(lines []string, x, y int) {
	var out bytes.Buffer
	out.WriteString("\x1b[?2026h\x1b[?25l") // 整屏一起换，不闪
	for i := range s.h {
		l := ""
		if i < len(lines) {
			l = lines[i]
		}
		if i >= len(s.last) || s.last[i] != l {
			if s.kitty {
				fmt.Fprintf(&out, "\x1b_Ga=d,d=y,y=%d,q=2\x1b\\", i+1)
			}
			fmt.Fprintf(&out, "\x1b[%d;1H\x1b[0m\x1b[K%s", i+1, l)
		}
	}
	fmt.Fprintf(&out, "\x1b[%d;%dH\x1b[?25h\x1b[?2026l", y+1, x+1) // 光标留在输入框，输入法的候选窗才跟着走
	s.last = lines
	os.Stdout.Write(out.Bytes())
}

func (s *screen) read() {
	raw := make(chan []byte)
	go func() {
		for {
			b := make([]byte, 4096)
			n, err := os.Stdin.Read(b)
			if err != nil {
				close(raw)
				return
			}
			raw <- b[:n]
		}
	}()
	var have []byte
	for {
		var late <-chan time.Time
		if len(have) > 0 { // 只收到半截：单独按的 Esc，或后面的还没到
			wait := 25 * time.Millisecond
			if bytes.HasPrefix(have, []byte("\x1b[200~")) { // 粘贴的内容丢了开头，后面的换行会变成回车
				wait = 2 * time.Second
			}
			late = time.After(wait)
		}
		select {
		case b, ok := <-raw:
			if !ok {
				s.events <- event{key: "quit"}
				return
			}
			have = append(have, b...)
		case <-late:
			if have[0] == 0x1b && len(have) == 1 {
				s.events <- event{key: "esc"}
			}
			have = nil
		}
		for len(have) > 0 {
			e, n := parseKey(have)
			if n == 0 {
				break
			}
			if have = have[n:]; e.key != "" {
				s.events <- e
			}
		}
	}
}

var (
	finals = map[byte]string{'A': "up", 'B': "down", 'C': "right", 'D': "left", 'H': "home", 'F': "end", 'Z': "shift-tab"}
	tildes = map[string]string{"1": "home", "3": "delete", "4": "end", "5": "page-up", "6": "page-down", "7": "home", "8": "end"}
	mods   = map[string]string{"2": "shift-", "3": "alt-", "5": "ctrl-"}
)

// 从开头认出一个按键，返回它占几个字节；0 表示还不完整
func parseKey(b []byte) (e event, n int) {
	if b[0] == 0x1b {
		if len(b) == 1 {
			return e, 0
		}
		switch b[1] {
		case ']', 'P', '_': // 终端对查询的回答，以 BEL 或 ESC \ 结尾
			end, size := bytes.IndexByte(b, 7), 1
			if i := bytes.Index(b, []byte("\x1b\\")); i > 0 && (end < 0 || i < end) {
				end, size = i, 2
			}
			if end < 0 {
				return e, 0
			}
			if v, ok := bytes.CutPrefix(b[:end], []byte("\x1b]11;")); ok {
				e = event{key: "background", text: string(v)}
			} else if string(b[:end]) == "\x1b_Gi=5471;OK" {
				e = event{key: "kitty"}
			}
			return e, end + size
		case '[', 'O':
			i := 2
			for i < len(b) && (b[i] < 0x40 || b[i] > 0x7e) {
				i++
			}
			if i == len(b) {
				return e, 0
			}
			args := strings.Split(string(b[2:i]), ";")
			mod := ""
			if len(args) == 2 {
				mod = mods[args[1]]
			}
			switch {
			case b[i] == '~' && args[0] == "200":
				end := bytes.Index(b, []byte("\x1b[201~"))
				if end < 0 {
					return e, 0
				}
				return event{key: "text", text: string(b[i+1 : end])}, end + 6
			case b[i] == '~' && tildes[args[0]] != "":
				e.key = mod + tildes[args[0]]
			case strings.HasPrefix(args[0], "<") && len(args) == 3:
				button, _ := strconv.Atoi(args[0][1:])
				e.x, _ = strconv.Atoi(args[1])
				e.y, _ = strconv.Atoi(args[2])
				e.x, e.y = e.x-1, e.y-1
				switch {
				case button&^28 == 0 && b[i] == 'M':
					e.key = "click"
				case button&^28 == 64:
					e.key = "wheel-up"
				case button&^28 == 65:
					e.key = "wheel-down"
				}
			case finals[b[i]] != "":
				e.key = mod + finals[b[i]]
			}
			return e, i + 1
		case 0x1b:
			return event{key: "esc"}, 1
		}
		e, n = parseKey(b[1:])
		if e.key == "text" && n > 0 {
			return event{key: "alt-" + e.text}, n + 1
		} else if e.key != "" {
			e.key = "alt-" + e.key
		}
		return e, n + min(n, 1)
	}
	switch c := b[0]; {
	case c == '\r':
		return event{key: "enter"}, 1
	case c == '\t':
		return event{key: "tab"}, 1
	case c == 0x7f || c == 8:
		return event{key: "backspace"}, 1
	case c < 0x20:
		return event{key: "ctrl-" + string(rune(c|0x60))}, 1
	}
	for n < len(b) && b[n] >= 0x20 && b[n] != 0x7f && (n == 0 || b[0] >= 0x80) { // 输入法一次送来的几个字算一次输入
		if !utf8.FullRune(b[n:]) {
			if n == 0 {
				return e, 0
			}
			break
		}
		_, size := utf8.DecodeRune(b[n:])
		n += size
	}
	return event{key: "text", text: string(b[:n])}, n
}

// 终端回答的背景色，如 rgb:1c1c/1c1c/1c1c
func isLight(rgb string) bool {
	sum := 0.0
	parts := strings.Split(strings.TrimPrefix(strings.TrimPrefix(rgb, "rgb:"), "rgba:"), "/")
	if len(parts) < 3 {
		return false
	}
	for i, weight := range []float64{.299, .587, .114} {
		v, err := strconv.ParseUint(parts[i], 16, 32)
		if err != nil {
			return false
		}
		sum += weight * float64(v) / float64(uint(1)<<(4*len(parts[i]))-1)
	}
	return sum > .5
}

func charWidth(c rune) int {
	switch {
	case c < 0x20 || c >= 0x7f && c < 0xa0 || c == 0xfeff:
		return 0
	case c < 0x300:
		return 1
	case unicode.In(c, unicode.Mn, unicode.Me, unicode.Cf):
		return 0
	case c > 0x2e80 || c >= 0x1100 && c < 0x1160:
		return 2
	}
	return 1
}

// Never split an extended grapheme, including ZWJ emoji and combining marks.
func cluster(s string) (int, int) {
	if s[0] < 128 && (len(s) == 1 || s[1] < 128) {
		return 1, charWidth(rune(s[0]))
	}
	g, _, w, _ := uniseg.FirstGraphemeClusterInString(s, -1)
	return len(g), w
}
func width(s string) (w int) {
	for len(s) > 0 {
		n, d := cluster(s)
		w += d
		s = s[n:]
	}
	return
}
func clip(s string, limit int) (int, int) {
	i, w := 0, 0
	for i < len(s) {
		n, d := cluster(s[i:])
		if w+d > limit {
			break
		}
		i += n
		w += d
	}
	return i, w
}

// 一行里从左往右写。超过 max 列就截断；控制字符一律丢掉，对话里的转义序列不能影响终端
type cells struct {
	theme theme
	fuzzy []string
	strings.Builder
	at  int
	bg  string
	off int // 这段从屏幕的第几列开始
}

func (r *cells) put(style, s string, max int) {
	if max <= 0 {
		return
	}
	cut, w := clip(s, max)
	if cut < len(s) {
		cut, w = clip(s, max-1)
	}
	style = r.theme.style(style)
	r.WriteString("\x1b[0" + r.bg)
	if style != "" {
		r.WriteString(";" + style)
	}
	r.WriteByte('m')
	for _, c := range s[:cut] {
		if c >= 0x20 && c < 0x7f || c >= 0xa0 && !unicode.Is(unicode.Bidi_Control, c) {
			r.WriteRune(c)
		}
	}
	if cut < len(s) {
		r.WriteString("…")
		w++
	}
	r.at += w
}

// 走到第 col 列。用绝对定位，个别字的宽度和终端算得不一样时，后面的列也不会歪
func (r *cells) to(col int) {
	if col > r.at {
		r.WriteString("\x1b[0" + r.bg + "m" + strings.Repeat(" ", col-r.at))
	}
	fmt.Fprintf(r, "\x1b[%dG", r.off+col+1)
	r.at = col
}

// 写一段文字，把 words 里的词标出来
func (r *cells) mark(style, hot, s string, words []string, max int) {
	if len(words) == 0 && len(r.fuzzy) == 0 {
		r.put(style, s, max)
		return
	}
	end := r.at + max
	for s != "" && r.at < end {
		from, size := len(s), 0
		matchStyle := hot
		for _, w := range words {
			if i := indexFold(bytesOf(s), w); len(w) > 0 && i >= 0 && (i < from || i == from && len(w) > size) {
				from, size = i, len(w)
			}
		}
		for _, w := range r.fuzzy {
			if i := tokenOffset(s, w); i >= 0 && i < from {
				from, size, matchStyle = i, len(w), fuzzyStyle
			}
		}
		if from > 0 {
			if n, w := clip(s[:from], end-r.at); n < from || size > 0 && w == end-r.at {
				r.put(style, s, end-r.at)
				return
			}
			r.put(style, s[:from], end-r.at)
		}
		if size > 0 {
			if width(s[from:from+size]) > end-r.at || width(s[from:from+size]) == end-r.at && from+size < len(s) {
				r.put(matchStyle, s[from:], end-r.at)
				return
			}
			r.put(matchStyle, s[from:from+size], end-r.at)
		}
		s = s[from+size:]
	}
}

// 按宽度折行，最多 limit 行；英文尽量在空格处断开
func wrap(s string, w, limit int) (out []string) {
	for para := range strings.SplitSeq(s, "\n") {
		para = strings.TrimRight(strings.ReplaceAll(para, "\t", "    "), " \r")
		for {
			if len(out) == limit {
				return
			}
			n, end, space := 0, len(para), 0
			for i := 0; i < len(para); {
				size, d := cluster(para[i:])
				c := para[i]
				if n += d; n > w {
					end = i
					break
				}
				if c == ' ' {
					space = i
				}
				i += size
			}
			if end == len(para) || end == 0 {
				out = append(out, para)
				break
			}
			if space > end*2/3 && para[end] < 0x80 {
				end = space
			}
			out = append(out, para[:end])
			para = strings.TrimLeft(para[end:], " ")
		}
	}
	return
}
