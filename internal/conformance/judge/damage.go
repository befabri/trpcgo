package judge

import (
	"bytes"
	"encoding/json"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
)

// node is a JSON value that keeps the order of its members and the spelling
// of its numbers.
type node struct {
	open byte     // '{', '[' or 0 for a scalar
	text string   // a scalar as written
	keys []string // the member names of an object
	list []*node  // members or elements
}

func parse(text string) *node {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	return read(dec)
}

func read(dec *json.Decoder) *node {
	tok, err := dec.Token()
	if err != nil {
		panic(err) // encoding/json wrote the text
	}
	switch tok := tok.(type) {
	case json.Delim:
		n := &node{open: byte(tok)}
		for dec.More() {
			if n.open == '{' {
				key, _ := dec.Token()
				n.keys = append(n.keys, key.(string))
			}
			n.list = append(n.list, read(dec))
		}
		_, _ = dec.Token()
		return n
	case json.Number:
		return &node{text: tok.String()}
	case string:
		return &node{text: quote(tok)}
	case bool:
		return &node{text: strconv.FormatBool(tok)}
	}
	return &node{text: "null"}
}

// fromJavaScript returns text as JavaScript writes it back: an integer beyond
// what a number holds exactly is rounded.
func fromJavaScript(text string) string {
	root, changed := parse(text), false
	var visit func(*node)
	visit = func(n *node) {
		for _, child := range n.list {
			visit(child)
		}
		if n.open != 0 || n.text[0] != '-' && (n.text[0] < '0' || n.text[0] > '9') {
			return
		}
		number, err := strconv.ParseFloat(n.text, 64)
		if err != nil || number != math.Trunc(number) {
			return
		}
		written := strconv.FormatFloat(number, 'f', -1, 64)
		exact, _ := new(big.Rat).SetString(n.text)
		if rounded, _ := new(big.Rat).SetString(written); exact.Cmp(rounded) != 0 {
			n.text, changed = written, true
		}
	}
	visit(root)
	if !changed {
		return text
	}
	var b strings.Builder
	root.write(&b)
	return b.String()
}

func quote(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(b.String(), "\n")
}

func (n *node) write(b *strings.Builder) {
	if n.open == 0 {
		b.WriteString(n.text)
		return
	}
	b.WriteByte(n.open)
	for i, child := range n.list {
		if i > 0 {
			b.WriteByte(',')
		}
		if n.open == '{' {
			b.WriteString(quote(n.keys[i]) + ":")
		}
		child.write(b)
	}
	b.WriteByte(n.open + 2)
}

// damage returns spellings of text with one thing changed in each: another
// value or kind of value, a member left out, added or renamed, an element
// added or dropped.
func damage(text string) []string {
	root := parse(text)
	var out []string
	emit := func() {
		var b strings.Builder
		root.write(&b)
		out = append(out, b.String())
	}
	var visit func(n *node)
	visit = func(n *node) {
		saved := *n
		swap := func(changed node) {
			*n = changed
			emit()
			*n = saved
		}
		for _, other := range replacements(n) {
			swap(node{text: other})
		}
		if n.open != '{' {
			swap(node{open: '{'})
		}
		if n.open != '[' {
			swap(node{open: '['})
		}
		switch n.open {
		case '{':
			for i := range n.list {
				swap(node{open: '{', keys: slices.Delete(slices.Clone(n.keys), i, i+1), list: slices.Delete(slices.Clone(n.list), i, i+1)})
				for _, key := range []string{"", "01", "x", "INFO"} {
					if !slices.Contains(n.keys, key) {
						keys := slices.Clone(n.keys)
						keys[i] = key
						swap(node{open: '{', keys: keys, list: n.list})
					}
				}
			}
			extra := &node{text: "1"}
			if len(n.list) > 0 {
				extra = n.list[0]
			}
			for _, key := range []string{"extra", "7", "__proto__"} {
				if _, open := Open[ProtoKeys]; open && key == "__proto__" {
					continue
				}
				if !slices.Contains(n.keys, key) {
					swap(node{open: '{', keys: append(slices.Clone(n.keys), key), list: append(slices.Clone(n.list), extra)})
				}
			}
		case '[':
			swap(node{open: '[', list: append(slices.Clone(n.list), &node{text: "null"})})
			if len(n.list) > 0 {
				swap(node{open: '[', list: n.list[1:]})
				swap(node{open: '[', list: append(slices.Clone(n.list), n.list[0])})
			}
		}
		for _, child := range n.list {
			visit(child)
		}
	}
	visit(root)
	return out
}

func replacements(n *node) []string {
	switch {
	case n.open != 0:
		return []string{"null", `"text"`, "1"}
	case n.text == "null":
		return []string{`""`, "0", "false"}
	case n.text == "true" || n.text == "false":
		return []string{"null", "1", quote(n.text), strconv.FormatBool(n.text != "true")}
	case n.text[0] == '"':
		return []string{"null", "1", `""`, `"a"`, `"abc"`, `"not a value"`, "true", n.text[:len(n.text)-1] + `!"`, `"1"`, `"null"`}
	}
	return []string{"null", quote(n.text), "0", "1", "-1", "0.5", "300", "70000", "4294967296", "1e30", "true"}
}
