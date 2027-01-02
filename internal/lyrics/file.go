package lyrics

import (
	"strconv"
	"strings"
)

// LRCLIB's word times come in a "Lyricsfile", a YAML document that it writes itself:
//
//	lines:
//	- text: Para amarte
//	  start_ms: 17320
//	  end_ms: 19088
//	  words:
//	  - text: 'Para '
//	    start_ms: 17320
//	  - text: amarte
//	    start_ms: 17860
//
// fileLines reads that much of YAML, a key and a value on each line. Anything else is no Lyricsfile it
// knows, and the song's lyrics by the line are used instead.

type word struct {
	text string
	ms   int
}

type fileLine struct {
	text       string
	start, end int
	words      []word
}

func fileLines(doc string) (lines []fileLine, ok bool) {
	in := false
	deep := -1 // the indent of the lines' own "- "
	for _, raw := range strings.Split(doc, "\n") {
		raw = strings.TrimRight(raw, "\r")
		text := strings.TrimLeft(raw, " ")
		indent := len(raw) - len(text)
		if !in {
			in = raw == "lines:"
			continue
		}
		if text == "" {
			continue
		}
		item := strings.HasPrefix(text, "- ")
		if indent == 0 && !item { // the next part of the document
			break
		}
		k, v, found := strings.Cut(strings.TrimPrefix(text, "- "), ":")
		if !found || v != "" && v[0] != ' ' {
			return nil, false
		}
		v = strings.TrimSpace(v)
		if item {
			if deep < 0 {
				deep = indent
			}
			if indent == deep {
				lines = append(lines, fileLine{start: -1, end: -1})
			} else if len(lines) > 0 {
				l := &lines[len(lines)-1]
				l.words = append(l.words, word{ms: -1})
			}
		}
		if len(lines) == 0 {
			return nil, false
		}
		l := &lines[len(lines)-1]
		var w *word // the word this line is of
		if at := indent - deep; len(l.words) > 0 && (item && at > 0 || at > 2) {
			w = &l.words[len(l.words)-1]
		}
		switch k {
		case "text":
			s, ok := scalar(v)
			if !ok {
				return nil, false
			}
			if w != nil {
				w.text = s
			} else {
				l.text = s
			}
		case "start_ms", "end_ms":
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 || n > 100*60*60*1000 {
				return nil, false
			}
			switch {
			case w != nil && k == "start_ms":
				w.ms = n
			case w != nil:
			case k == "start_ms":
				l.start = n
			default:
				l.end = n
			}
		}
	}
	return lines, len(lines) > 0
}

// scalar is a YAML string on one line: plain, 'single' or "double" quoted.
func scalar(v string) (string, bool) {
	if v == "" {
		return "", true
	}
	switch v[0] {
	case '\'':
		if len(v) < 2 || v[len(v)-1] != '\'' {
			return "", false // it goes on, on the next line
		}
		in := v[1 : len(v)-1]
		if strings.Contains(strings.ReplaceAll(in, "''", ""), "'") {
			return "", false
		}
		return strings.ReplaceAll(in, "''", "'"), true
	case '"':
		s, err := strconv.Unquote(v) // YAML's escapes that Go lacks are turned down
		return s, err == nil
	case '|', '>', '&', '*', '!', '{', '[', '%', '@', '`':
		return "", false
	}
	return v, true
}

// wordLRC is the Lyricsfile's lines as LRC with a time before each word and one at the line's end. A
// line whose words don't add up keeps only its own time. False when no line is timed by the word.
func wordLRC(doc string) (string, bool) {
	lines, ok := fileLines(doc)
	if !ok {
		return "", false
	}
	var b strings.Builder
	any := false
	for _, l := range lines {
		text := strings.ReplaceAll(l.text, "\n", " ")
		if l.start < 0 {
			return "", false
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		b.WriteString("[" + clock(l.start) + "]")
		if !l.timed() {
			b.WriteString(text + "\n")
			continue
		}
		any = true
		last := 0
		for _, w := range l.words {
			b.WriteString("<" + clock(w.ms) + ">" + strings.ReplaceAll(w.text, "\n", " "))
			last = w.ms
		}
		if l.end > last {
			b.WriteString("<" + clock(l.end) + ">")
		}
		b.WriteString("\n")
	}
	return b.String(), any && b.Len() <= Max
}

// timed is whether the line's words are its text, each starting no earlier than the one before.
func (l fileLine) timed() bool {
	all, last := "", 0
	for _, w := range l.words {
		if w.ms < last {
			return false
		}
		last = w.ms
		all += w.text
	}
	return len(l.words) > 0 && strings.Join(strings.Fields(all), " ") == strings.Join(strings.Fields(l.text), " ")
}
