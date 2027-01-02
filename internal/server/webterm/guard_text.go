package webterm

import (
	"regexp"
	"strings"
)

// activeText returns the part of a command that can run: here-document bodies
// that are only written to a file, comments, and text quoted to a program that
// only prints, stores or matches it are left out.
func activeText(cmd string) string {
	segs := splitCommandSegments(stripComments(stripHeredocs(cmd)))
	for i, seg := range segs {
		if low := strings.ToLower(seg); quotesOnlyText(low) {
			segs[i] = blankQuotes(seg)
		}
	}
	return strings.Join(segs, "\n")
}

// quotesOnlyText reports whether nothing in low can run its quoted arguments:
// every stage prints, stores or filters text, and it goes to no start-up file.
func quotesOnlyText(low string) bool {
	if strings.Contains(low, "$(") || strings.Contains(low, "`") || strings.Contains(low, "(") && strings.Contains(low, ">(") || reStartupFile.MatchString(low) {
		return false
	}
	progs := stagePrograms(low)
	for _, p := range progs {
		if !textPrograms[p] && !filterPrograms[p] {
			return false
		}
	}
	return len(progs) > 0
}

// Files whose content runs later or grants access.
var reStartupFile = regexp.MustCompile(`authorized_keys|/etc/|/cron|\.\w*(rc|profile|login|logout)\b`)

func blankQuotes(s string) string {
	var out strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
				out.WriteByte(c)
			}
		case c == '\\' && i+1 < len(s):
			out.WriteString(s[i : i+2])
			i++
		case c == '\'' || c == '"':
			quote = c
			out.WriteByte(c)
		default:
			out.WriteByte(c)
		}
	}
	return out.String()
}

// stripComments drops shell comments. Escapes and quotes are followed, so a
// '#' inside a string never hides the command after it.
func stripComments(s string) string {
	var out strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && quote != '\'' && i+1 < len(s):
			out.WriteByte(c)
			i++
			c = s[i]
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '#' && (i == 0 || strings.IndexByte(" \t\r\n;", s[i-1]) >= 0):
			for i < len(s) && s[i] != '\n' && s[i] != '\r' {
				i++
			}
			if i == len(s) {
				return out.String()
			}
			c = s[i]
		}
		out.WriteByte(c)
	}
	return out.String()
}

// insideQuotes reports whether the text following s starts inside a string.
func insideQuotes(s string) bool {
	var quote byte
	s = stripComments(s)
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && quote != '\'':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		}
	}
	return quote != 0
}

var reHeredoc = regexp.MustCompile(`(^|[^<])<<-?\s*(["']?)([A-Za-z_][A-Za-z0-9_]*)["']?`)

// stripHeredocs drops the bodies of here-documents that are only written
// somewhere. A body stays, and is judged, when a program other than cat, tee or
// kubectl reads it, when it has no end in s, or when s goes on to run a file.
func stripHeredocs(s string) string {
	if !strings.Contains(s, "<<") {
		return s
	}
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"), "\n")
	var out []string
	for i := 0; i < len(lines); i++ {
		out = append(out, lines[i])
		word, quoted := dataHeredoc(strings.Join(out[:len(out)-1], "\n")+"\n", lines[i])
		if word == "" {
			continue
		}
		end := i + 1
		for end < len(lines) && strings.TrimLeft(lines[end], "\t") != word {
			end++
		}
		if end == len(lines) || runsWrittenFile(lines[i], strings.Join(lines[end+1:], "\n")) {
			continue
		}
		for _, line := range lines[i+1 : end] {
			if !quoted && (strings.Contains(line, "$(") || strings.Contains(line, "`")) {
				out = append(out, line) // expanded, so it runs
			}
		}
		i = end
	}
	return strings.Join(out, "\n")
}

// dataHeredoc returns the end word of a here-document line opens as plain data,
// and whether the word is quoted. before is the text preceding line.
func dataHeredoc(before, line string) (word string, quoted bool) {
	m := reHeredoc.FindStringSubmatchIndex(line)
	if m == nil || strings.Contains(line, ">(") || strings.Contains(line[:m[0]], "((") || insideQuotes(before+line[:m[3]]) {
		return "", false
	}
	for _, seg := range splitCommandSegments(line) {
		for _, p := range stagePrograms(seg) {
			if p != "cat" && p != "tee" && p != "kubectl" {
				return "", false
			}
		}
	}
	return line[m[6]:m[7]], m[4] != m[5]
}

// runsWrittenFile reports whether rest runs a file named on the line that wrote it.
func runsWrittenFile(line, rest string) bool {
	for _, p := range runPaths(rest) {
		if name := urlBase(p); len(name) > 1 && strings.Contains(line, name) {
			return true
		}
	}
	return false
}
