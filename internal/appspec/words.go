package appspec

import (
	"fmt"
	"strings"
)

// wordError is why a string command does not split: a problem code and, for
// a shell operator, the operator.
type wordError struct {
	code     string
	operator string
}

// splitTemplate splits a string command into word templates the way compose
// splits it after interpolation: variables are swapped for tokens that cannot
// be quoted or split, the words split, and the tokens swapped back. The
// platform's values hold no blanks, quotes or backslashes, and the parser
// refuses a default that does and a job parameter here, so splitting before
// substituting gives the same words as compose.
func splitTemplate(segs []segment) ([]string, *wordError) {
	var b strings.Builder
	var vars []segment
	for _, seg := range segs {
		if seg.name == "" {
			b.WriteString(seg.text)
			continue
		}
		fmt.Fprintf(&b, "\x00%d\x00", len(vars))
		vars = append(vars, seg)
	}
	words, err := splitWords(b.String())
	if err != nil {
		return nil, err
	}
	for i, w := range words {
		// A word's literal text keeps $ doubled, so the word is a template.
		w = strings.ReplaceAll(w, "$", "$$")
		for j, v := range vars {
			w = strings.ReplaceAll(w, fmt.Sprintf("\x00%d\x00", j), v.template())
		}
		words[i] = w
	}
	return words, nil
}

// splitWords splits a command written as one string the way compose does
// (go-shellwords without environment or backtick expansion): words separate
// at unquoted whitespace, single quotes keep everything literally, double
// quotes group, and a backslash outside single quotes takes the next
// character literally. Nothing runs a shell: unquoted shell operators and
// command substitution are refused rather than passed on as words.
func splitWords(s string) ([]string, *wordError) {
	var (
		words          []string
		buf            strings.Builder
		inWord         bool
		single, double bool
		escaped        bool
	)
	for _, r := range s {
		switch {
		case escaped:
			buf.WriteRune(r)
			escaped, inWord = false, true
		case single:
			if r == '\'' {
				single = false
			} else {
				buf.WriteRune(r)
			}
		case r == '\\':
			escaped, inWord = true, true
		case double:
			if r == '"' {
				double = false
			} else {
				buf.WriteRune(r)
			}
		case r == '\'':
			single, inWord = true, true
		case r == '"':
			double, inWord = true, true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if inWord {
				words = append(words, buf.String())
				buf.Reset()
				inWord = false
			}
		case strings.ContainsRune(";&|<>`()", r):
			return nil, &wordError{code: CodeCommandShellOperator, operator: string(r)}
		default:
			buf.WriteRune(r)
			inWord = true
		}
	}
	switch {
	case single || double:
		return nil, &wordError{code: CodeCommandQuote}
	case escaped:
		return nil, &wordError{code: CodeCommandBackslash}
	}
	if inWord {
		words = append(words, buf.String())
	}
	return words, nil
}
