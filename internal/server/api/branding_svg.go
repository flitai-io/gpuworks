package api

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"golang.org/x/net/html/charset"
)

var errSVGInvalid = errors.New("not a readable SVG document")

// svgUnsafeError names what in an SVG could run or embed a page.
type svgUnsafeError struct{ found string }

func (e *svgUnsafeError) Error() string {
	return "an SVG logo cannot contain " + e.found
}

// svgFoundMaxRunes bounds the part of the file a refusal repeats.
const svgFoundMaxRunes = 64

func unsafeSVG(found string) error {
	if runes := []rune(found); len(runes) > svgFoundMaxRunes {
		found = string(runes[:svgFoundMaxRunes]) + "…"
	}
	return &svgUnsafeError{found: found}
}

const xhtmlNamespace = "http://www.w3.org/1999/xhtml"

var (
	// svgRefusedElements run code or bring a page into the image.
	svgRefusedElements = []string{"script", "foreignObject", "iframe", "object", "embed", "meta"}

	// Illustrator declares its namespaces this way: <!ENTITY ns_svg "http://…">.
	// The length bound keeps a small file from growing without limit when it
	// repeats an entity; 256 bytes hold any namespace URI.
	svgPlainEntity = regexp.MustCompile(`<!ENTITY\s+([\w.:-]+)\s+(?:"([^"<&%]{0,256})"|'([^'<&%]{0,256})')\s*>`)
	svgDeclaration = regexp.MustCompile(`<[!?][\w:-]*`)
)

// checkSVG accepts a well-formed document whose root is svg and that carries
// nothing a browser could run when the file is opened directly.
func checkSVG(raw []byte) error {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.CharsetReader = charset.NewReaderLabel
	depth, roots, doctypes := 0, 0, 0
	for {
		token, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("%w: %v", errSVGInvalid, err)
		}
		switch t := token.(type) {
		case xml.ProcInst:
			// Any other instruction, such as xml-stylesheet, can load a program.
			if t.Target != "xml" {
				return unsafeSVG("<?" + t.Target + "?>")
			}
		case xml.Directive:
			doctypes++
			if doctypes > 1 || roots > 0 {
				return fmt.Errorf("%w: a DOCTYPE is repeated or out of place", errSVGInvalid)
			}
			if dec.Entity, err = svgEntities("<!" + string(t) + ">"); err != nil {
				return err
			}
		case xml.StartElement:
			if depth == 0 {
				roots++
				if roots > 1 || t.Name.Local != "svg" {
					return fmt.Errorf("%w: the root element is not a single svg", errSVGInvalid)
				}
			}
			depth++
			if err := checkSVGElement(t); err != nil {
				return err
			}
		case xml.EndElement:
			depth--
		}
	}
	if roots == 0 {
		return fmt.Errorf("%w: it has no svg element", errSVGInvalid)
	}
	return nil
}

func checkSVGElement(el xml.StartElement) error {
	for _, name := range svgRefusedElements {
		if strings.EqualFold(el.Name.Local, name) {
			return unsafeSVG("<" + name + ">")
		}
	}
	if el.Name.Space == xhtmlNamespace {
		return unsafeSVG("<" + el.Name.Local + ">")
	}
	for _, attr := range el.Attr {
		if attr.Name.Space == "" && len(attr.Name.Local) > 2 && strings.EqualFold(attr.Name.Local[:2], "on") {
			return unsafeSVG(attr.Name.Local)
		}
		if runsScriptURL(attr.Value) {
			return unsafeSVG("javascript:")
		}
	}
	return nil
}

// runsScriptURL reports a javascript: address in any attribute: an animation
// can set a link from its own attributes, whose values is a list separated by
// semicolons. A browser drops white space and control characters in a scheme.
func runsScriptURL(value string) bool {
	value = strings.ToLower(strings.Map(func(c rune) rune {
		if c <= ' ' {
			return -1
		}
		return c
	}, value))
	for part := range strings.SplitSeq(value, ";") {
		if strings.HasPrefix(part, "javascript:") {
			return true
		}
	}
	return false
}

// svgEntities reads the entities a DOCTYPE declares. Only short plain text is
// allowed: a browser parses an entity's value as markup, so one with a tag or
// a reference in it could bring in an element this check never sees. Any other
// declaration is refused, as an ATTLIST gives elements attributes the decoder
// does not report.
func svgEntities(doctype string) (map[string]string, error) {
	entities := map[string]string{}
	for _, m := range svgPlainEntity.FindAllStringSubmatch(doctype, -1) {
		entities[m[1]] = m[2] + m[3]
	}
	rest := svgDeclaration.FindAllString(svgPlainEntity.ReplaceAllString(doctype, ""), -1)
	if len(rest) == 0 || !strings.EqualFold(rest[0], "<!DOCTYPE") {
		return nil, fmt.Errorf("%w: a declaration is out of place", errSVGInvalid)
	}
	if len(rest) > 1 {
		return nil, unsafeSVG(rest[1] + ">")
	}
	return entities, nil
}
