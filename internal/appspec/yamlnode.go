package appspec

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Helpers reading the compose file as a YAML node tree, so every key can be
// checked (and refused with its reason) rather than dropped by a decoder.
// Each reports what is wrong to the parser and answers ok=false; the caller
// skips the value and goes on, so one pass finds every problem.

type keyValue struct {
	key   string
	path  string
	knode *yaml.Node
	value *yaml.Node
}

var plainKeyRE = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// child is the path of key below parent: parent.key, or parent["key"] when
// the key is not a plain word (a volume target, say).
func child(parent, key string) string {
	if !plainKeyRE.MatchString(key) {
		key = strconv.Quote(key)
		if parent == "" {
			return key
		}
		return parent + "[" + key + "]"
	}
	if parent == "" {
		return key
	}
	return parent + "." + key
}

func index(parent string, i int) string { return fmt.Sprintf("%s[%d]", parent, i) }

func (p *parser) anchored(n *yaml.Node, path string) bool {
	if n.Kind == yaml.AliasNode || n.Anchor != "" {
		p.add(n, path, CodeAnchorUnsupported, "YAML anchors and aliases are not supported")
		return true
	}
	return false
}

func (p *parser) wrongType(n *yaml.Node, path, want string) {
	p.add(n, path, CodeWrongType, path+" must be a "+want, "want", want)
}

// mapping reads a mapping's pairs in order, refusing duplicate keys and merge
// keys (the first of a duplicate is kept).
func (p *parser) mapping(n *yaml.Node, path string) ([]keyValue, bool) {
	if p.anchored(n, path) {
		return nil, false
	}
	if n.Kind != yaml.MappingNode {
		p.wrongType(n, path, "mapping")
		return nil, false
	}
	seen := map[string]bool{}
	out := make([]keyValue, 0, len(n.Content)/2)
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if k.Kind != yaml.ScalarNode || k.Tag == "!!merge" {
			p.add(k, path, CodeKeyInvalid, "only plain keys are supported (no merge keys)")
			continue
		}
		kp := child(path, k.Value)
		if seen[k.Value] {
			p.add(k, kp, CodeKeyDuplicate, k.Value+" appears twice", "key", k.Value)
			continue
		}
		seen[k.Value] = true
		if p.anchored(v, kp) {
			continue
		}
		out = append(out, keyValue{key: k.Value, path: kp, knode: k, value: v})
	}
	return out, true
}

func isNull(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.Tag == "!!null"
}

// rawScalar is a scalar's text as written: a value the platform
// interpolates.
func (p *parser) rawScalar(n *yaml.Node, path string) (string, bool) {
	if n.Kind != yaml.ScalarNode || isNull(n) {
		p.wrongType(n, path, "value")
		return "", false
	}
	return n.Value, true
}

// scalar is a value the platform does not interpolate: $$ reads as $, and a
// variable is refused (compose would substitute it).
func (p *parser) scalar(n *yaml.Node, path string) (string, bool) {
	raw, ok := p.rawScalar(n, path)
	if !ok {
		return "", false
	}
	return p.literal(n, path, raw)
}

// literal is s with $$ read as $, refusing any variable.
func (p *parser) literal(n *yaml.Node, path, s string) (string, bool) {
	segs, lerr := lexInterpolation(s)
	if lerr != nil {
		p.lexProblem(n, path, lerr)
		return "", false
	}
	var b strings.Builder
	for _, seg := range segs {
		if seg.name != "" {
			p.add(n, path, CodeVariableForbidden, "${"+seg.name+"}: variables are not allowed here", "variable", seg.name)
			return "", false
		}
		b.WriteString(seg.text)
	}
	return b.String(), true
}

func (p *parser) lexProblem(n *yaml.Node, path string, e *lexError) {
	p.add(n, path, e.code, e.message+" (at "+strconv.Quote(e.text)+")", e.param, e.text)
}

func (p *parser) boolean(n *yaml.Node, path string) (bool, bool) {
	if n.Kind != yaml.ScalarNode || n.Tag != "!!bool" {
		p.wrongType(n, path, "boolean")
		return false, false
	}
	var b bool
	err := n.Decode(&b)
	return b, err == nil
}

func (p *parser) integer(n *yaml.Node, path string) (int, bool) {
	if n.Kind != yaml.ScalarNode || n.Tag != "!!int" {
		p.wrongType(n, path, "integer")
		return 0, false
	}
	v, err := strconv.Atoi(n.Value)
	if err != nil {
		p.wrongType(n, path, "integer")
		return 0, false
	}
	return v, true
}

func (p *parser) number(n *yaml.Node, path string) (float64, bool) {
	if n.Kind != yaml.ScalarNode || (n.Tag != "!!int" && n.Tag != "!!float") {
		p.wrongType(n, path, "number")
		return 0, false
	}
	v, ok := parseNumber(n.Value)
	if !ok {
		p.wrongType(n, path, "number")
		return 0, false
	}
	return v, true
}

// list reads a sequence's items.
func (p *parser) list(n *yaml.Node, path string) ([]*yaml.Node, bool) {
	if p.anchored(n, path) {
		return nil, false
	}
	if n.Kind != yaml.SequenceNode {
		p.wrongType(n, path, "list")
		return nil, false
	}
	for i, item := range n.Content {
		if p.anchored(item, index(path, i)) {
			return nil, false
		}
	}
	return n.Content, true
}

// stringList reads a list of literal values.
func (p *parser) stringList(n *yaml.Node, path string) ([]string, bool) {
	items, ok := p.list(n, path)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(items))
	good := true
	for i, item := range items {
		v, ok := p.scalar(item, index(path, i))
		good = good && ok
		out = append(out, v)
	}
	return out, good
}

// text reads {en, zh}; both must be given and not blank.
func (p *parser) text(n *yaml.Node, path string) (Text, bool) {
	kvs, ok := p.mapping(n, path)
	if !ok {
		return Text{}, false
	}
	var t Text
	good := true
	for _, kv := range kvs {
		var v string
		var vok bool
		switch kv.key {
		case "en":
			v, vok = p.scalar(kv.value, kv.path)
			t.EN = v
		case "zh":
			v, vok = p.scalar(kv.value, kv.path)
			t.ZH = v
		default:
			p.add(kv.knode, kv.path, CodeTextLanguage, kv.key+": unknown language (en, zh)", "language", kv.key)
			vok = false
		}
		good = good && vok
	}
	if good && (strings.TrimSpace(t.EN) == "" || strings.TrimSpace(t.ZH) == "") {
		p.add(n, path, CodeTextIncomplete, path+" needs both en and zh", "field", path)
		good = false
	}
	return t, good
}

// unknownKey reports a key inside x-gpuworks that the format does not have.
func (p *parser) unknownKey(kv keyValue, allowed string) {
	p.add(kv.knode, kv.path, CodeExtensionKeyUnknown, kv.key+": unknown field ("+allowed+")", "key", kv.key, "allowed", allowed)
}

// required reports a missing field of the mapping n.
func (p *parser) required(n *yaml.Node, path, field string) {
	p.add(n, child(path, field), CodeFieldRequired, child(path, field)+" is required", "field", field)
}
