package webterm

import (
	"regexp"
	"sort"
	"strings"
)

// activeText returns the part of a command that can run: here-document bodies
// that are only written to a file, comments, and text quoted to a program that
// only prints, stores or matches it are left out.
func activeText(cmd string) string {
	ran := ranFiles(strings.ToLower(cmd))
	text := reStartedBy.ReplaceAllString(stripHeredocs(cmd, ran), "")
	segs := splitCommandSegments(stripComments(text))
	cron := reInstallsCrontab.MatchString(cmd)
	for i, seg := range segs {
		low := strings.ToLower(seg)
		if f := stageFields(low); cron && len(f) > 0 && (f[0] == "echo" || f[0] == "printf") {
			segs[i] += "\n" + reStartedBy.ReplaceAllString(quotedText(seg), "")
			continue
		}
		if !quotesOnlyText(low) {
			continue
		}
		if namesAny(low, ran) {
			segs[i] += "\n" + quotedText(seg) // written to a script that runs
		} else {
			segs[i] = blankQuotes(seg)
		}
	}
	return strings.Join(segs, "\n")
}

var (
	// What precedes the command on a crontab line or in a systemd unit.
	reStartedBy       = regexp.MustCompile(`(?m)^[ \t]*(@[a-z]+[ \t]+|([0-9*/,-]+[ \t]+){5}|Exec(Start|StartPre|StartPost|Stop)=[-@:+!]*)(root[ \t]+)?`)
	reInstallsCrontab = regexp.MustCompile(`\|\s*(sudo\s+)?crontab\s+(-u\s+\S+\s+)?-\s*($|[;&|)\n])`)
)

// ranFiles returns the base names of the files low runs, so that text written
// to one of them is judged as the commands it is.
func ranFiles(low string) map[string]bool {
	names := map[string]bool{}
	for _, p := range runPaths(low) {
		if name := urlBase(p); name != "" {
			names[name] = true
		}
	}
	return names
}

func namesAny(low string, files map[string]bool) bool {
	words := strings.FieldsFunc(low, func(r rune) bool { return strings.ContainsRune(" \t\n|&;<>()\"'", r) })
	for _, w := range words {
		if files[urlBase(w)] {
			return true
		}
	}
	return false
}

// quotesOnlyText reports whether nothing in low can run its quoted arguments:
// every stage prints, stores or filters text, and it goes to no start-up file.
func quotesOnlyText(low string) bool {
	if strings.Contains(low, "$(") || strings.Contains(low, "`") || strings.Contains(low, ">(") || reStartupFile.MatchString(low) {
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
var reStartupFile = regexp.MustCompile(`authorized_keys|bash_aliases|/etc/|/cron|\.\w*(rc|profile|login|logout)\b`)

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

// quotedText returns what seg quotes, one string per line.
func quotedText(seg string) string {
	var out strings.Builder
	var quote byte
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		switch {
		case quote != 0 && c == quote:
			quote = 0
			out.WriteByte('\n')
		case quote != 0 && c == '\\' && i+1 < len(seg) && seg[i+1] == 'n': // printf
			out.WriteByte('\n')
			i++
		case quote != 0:
			out.WriteByte(c)
		case c == '\'' || c == '"':
			quote = c
		}
	}
	return out.String()
}

// quoteScanner follows shell quoting over text handed to it piece by piece.
type quoteScanner struct{ quote byte }

// scan copies s to out without its comments. Escapes and quotes are followed,
// so a '#' inside a string never hides the command after it. A comment behind a
// command that holds a command separator stays: an interactive zsh runs it.
func (q *quoteScanner) scan(s string, out *strings.Builder) {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && q.quote != '\'' && i+1 < len(s):
			out.WriteByte(c)
			i++
			c = s[i]
		case q.quote != 0:
			if c == q.quote {
				q.quote = 0
			}
		case c == '\'' || c == '"':
			q.quote = c
		case c == '#' && (i == 0 || strings.IndexByte(" \t\r\n;", s[i-1]) >= 0):
			end := i + 1
			for end < len(s) && s[end] != '\n' && s[end] != '\r' {
				end++
			}
			lineStart := strings.LastIndexAny(s[:i], "\r\n") + 1
			if strings.TrimSpace(s[lineStart:i]) != "" && strings.ContainsAny(s[i:end], ";|&") {
				out.WriteString(s[i:end])
			}
			if end == len(s) {
				return
			}
			i = end
			c = s[i]
		}
		out.WriteByte(c)
	}
}

func stripComments(s string) string {
	var out strings.Builder
	(&quoteScanner{}).scan(s, &out)
	return out.String()
}

var reHeredoc = regexp.MustCompile(`(^|[^<])<<-?\s*(["']?)([A-Za-z_][A-Za-z0-9_]*)["']?`)

// stripHeredocs drops the bodies of here-documents that are only written
// somewhere. A body stays, and is judged, when a program other than cat, tee or
// kubectl apply reads it, when it has no end in s, or when it goes to a start-up
// file or to one of the files in ran.
func stripHeredocs(s string, ran map[string]bool) string {
	if !strings.Contains(s, "<<") {
		return s
	}
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"), "\n")
	at := make(map[string][]int, len(lines)) // where each line's text occurs, in order
	for i, line := range lines {
		word := strings.TrimLeft(line, "\t")
		at[word] = append(at[word], i)
	}
	var (
		out     []string
		quoting quoteScanner
		discard strings.Builder
	)
	keep := func(line string) {
		out = append(out, line)
		discard.Reset()
		quoting.scan(line+"\n", &discard)
	}
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		word, quoted, plain := dataHeredoc(quoting, line)
		if word == "" {
			keep(line)
			continue
		}
		keep(plain)
		ends := at[word]
		n := sort.SearchInts(ends, i+1)
		low := strings.ToLower(line)
		if n == len(ends) || reStartupFile.MatchString(low) || namesAny(low, ran) {
			continue
		}
		for _, body := range lines[i+1 : ends[n]] {
			if !quoted && (strings.Contains(body, "$(") || strings.Contains(body, "`")) {
				keep(body) // expanded, so it runs
			}
		}
		i = ends[n]
	}
	return strings.Join(out, "\n")
}

// dataHeredoc returns the end word of a here-document line opens as plain data,
// whether the word is quoted, and the line with the word unquoted. quoting is
// the state line starts in.
func dataHeredoc(quoting quoteScanner, line string) (word string, quoted bool, plain string) {
	m := reHeredoc.FindStringSubmatchIndex(line)
	if m == nil || strings.Contains(line, ">(") || strings.Contains(line[:m[0]], "((") {
		return "", false, ""
	}
	var discard strings.Builder
	if quoting.scan(line[:m[3]], &discard); quoting.quote != 0 {
		return "", false, ""
	}
	for _, seg := range splitCommandSegments(line) {
		for _, stage := range splitStages(seg) {
			f := stageFields(stage)
			if len(f) == 0 || f[0] == "cat" || f[0] == "tee" {
				continue
			}
			if f[0] != "kubectl" || !(containsWord(stage, "apply") || containsWord(stage, "create")) || containsWord(stage, "exec") {
				return "", false, ""
			}
		}
	}
	word = line[m[6]:m[7]]
	return word, m[4] != m[5], line[:m[4]] + word + line[m[1]:]
}
