package typemap

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// UniqueTypeNames assigns TypeScript names to the Go types identified by ids.
// Types that share a short name are prefixed with title-cased package path
// segments, from the last segment backwards until the group is distinct, so
// a/models.User and b/models.User become AModelsUser and BModelsUser. A type
// named after a reserved name is prefixed the same way, so wire.Error becomes
// WireError. A prefixed name that still matches another type's name, or a
// reserved one, takes a numeric suffix in sorted id order. Every name is an
// identifier TypeScript accepts, as [typeScriptIdentifier] makes it.
func UniqueTypeNames(ids []string, shortName, pkgPath func(id string) string) map[string]string {
	result := make(map[string]string, len(ids))
	groups := make(map[string][]string)
	for _, id := range ids {
		name := typeScriptIdentifier(shortName(id))
		groups[name] = append(groups[name], id)
	}
	renamed := make(map[string]bool)
	for name, group := range groups {
		if len(group) == 1 && !reservedTypeNames[name] {
			result[group[0]] = name
			continue
		}
		slices.Sort(group)
		for depth := 1; ; depth++ {
			candidates := make(map[string]string, len(group))
			counts := make(map[string]int, len(group))
			deeper := false
			for _, id := range group {
				segments := packageNameSegments(pkgPath(id))
				if depth < len(segments) {
					deeper = true
				}
				candidate := strings.Join(segments[max(0, len(segments)-depth):], "") + name
				candidates[id] = candidate
				counts[candidate]++
			}
			distinct := true
			for _, candidate := range candidates {
				if counts[candidate] > 1 {
					distinct = false
					break
				}
			}
			if distinct || !deeper {
				for id, candidate := range candidates {
					result[id] = candidate
					renamed[id] = true
				}
				break
			}
		}
	}
	// A type that keeps its own short name wins over a renamed one.
	ordered := slices.SortedFunc(maps.Keys(result), func(a, b string) int {
		return cmp.Or(cmp.Compare(boolRank(renamed[a]), boolRank(renamed[b])), cmp.Compare(a, b))
	})
	used := maps.Clone(reservedTypeNames)
	for _, id := range ordered {
		// A package prefix can begin with a digit.
		name := typeScriptIdentifier(result[id])
		result[id] = name
		if !used[name] {
			used[name] = true
			continue
		}
		for n := 2; ; n++ {
			if candidate := name + strconv.Itoa(n); !used[candidate] {
				result[id] = candidate
				used[candidate] = true
				break
			}
		}
	}
	return result
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// typeScriptIdentifier returns name as an identifier TypeScript accepts. A
// rune TypeScript rejects becomes _u and its code point in hex, and a name
// that begins with a rune TypeScript allows only later gets a leading
// underscore. Go takes identifier letters and digits from the Unicode version
// of its toolchain, which can be newer than the one TypeScript knows.
func typeScriptIdentifier(name string) string {
	var b strings.Builder
	for i, r := range name {
		switch {
		case unicode.Is(typeScriptIdentifierStart, r):
		case unicode.Is(typeScriptIdentifierContinue, r):
			if i == 0 {
				b.WriteByte('_')
			}
		default:
			fmt.Fprintf(&b, "_u%04X", r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// typeScriptIdentifierPart reports whether TypeScript accepts r after the
// first rune of an identifier.
func typeScriptIdentifierPart(r rune) bool {
	return unicode.Is(typeScriptIdentifierStart, r) || unicode.Is(typeScriptIdentifierContinue, r)
}

// packageNameSegments turns each path segment into identifier text, dropping
// punctuation and capitalizing the letter that follows it: "go-models" becomes
// GoModels and "github.com" becomes GithubCom. It keeps the letters and
// digits TypeScript accepts in an identifier.
func packageNameSegments(path string) []string {
	var segments []string
	for segment := range strings.SplitSeq(path, "/") {
		var b strings.Builder
		upper := true
		for _, r := range segment {
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' || !typeScriptIdentifierPart(r) {
				upper = true
				continue
			}
			if upper {
				// A newer Unicode version can pair a letter with a capital
				// TypeScript does not know yet.
				if capital := unicode.ToUpper(r); typeScriptIdentifierPart(capital) {
					r = capital
				}
				upper = false
			}
			b.WriteRune(r)
		}
		if b.Len() > 0 {
			segments = append(segments, b.String())
		}
	}
	return segments
}

//go:generate go run gennames.go

// reservedTypeNames are TypeScript's keywords and ECMAScript global types,
// read from TypeScript by gennames.go, and the names generated files declare.
// Generated files use Record and Partial, and a declaration named after any
// other global type shadows the built-in wherever it is imported.
// Environment libraries such as DOM are left out: they declare hundreds of
// ordinary names, and nothing generated refers to them.
var reservedTypeNames = func() map[string]bool {
	names := make(map[string]bool)
	for _, group := range [][]string{typeScriptKeywords, typeScriptGlobalTypes, generatedTypeNames} {
		for _, name := range group {
			names[name] = true
		}
	}
	return names
}()

// generatedTypeNames are declared or imported by the generated files. The
// Zod module declares its helpers with a $ prefix, as it does the shape type
// of each Go type, so a Go type named GoWire would declare $GoWire twice.
var generatedTypeNames = []string{
	"AppRouter", "AppRouterRecord", "RouterInputs", "RouterOutputs",
	"TRPCMutationProcedure", "TRPCQueryProcedure", "TRPCRouterCaller", "TRPCRouterDef", "TRPCSubscriptionProcedure",
	"inferRouterInputs", "inferRouterOutputs",
	"GoCheck", "GoJSONDecoder", "GoWire", "GoWireFailure",
	"ZodOutdated", "ZodSupported", "ZodVersionCheck",
}

// TypeScriptIdentifiers returns the identifiers in TypeScript source text,
// skipping string literals, regular expression literals, comments and the
// text of template literals. The code a template literal substitutes with
// ${ } is scanned, so an identifier inside one still counts.
func TypeScriptIdentifiers(s string) map[string]bool {
	scanner := identifierScanner{source: s, identifiers: make(map[string]bool)}
	scanner.code(false)
	return scanner.identifiers
}

// TypeScriptTypeReferences returns the identifiers a TypeScript type refers
// to: those TypeScriptIdentifiers finds, without the names of object members,
// parameters and tuple labels. In { T: string } the member T is a name of its
// own, whatever else is called T.
func TypeScriptTypeReferences(s string) map[string]bool {
	scanner := identifierScanner{source: s, identifiers: make(map[string]bool), typeOnly: true}
	scanner.code(false)
	return scanner.identifiers
}

type identifierScanner struct {
	source      string
	pos         int
	identifiers map[string]bool
	// typeOnly reads the source as a type and leaves out the names that
	// refer to nothing.
	typeOnly bool
}

// namesMember reports whether the word that ends at source[end] of a type
// names an object member, a parameter or a tuple label: it opens a member or
// an element, as the byte before it tells, and a colon follows it. The
// branches of a conditional type follow a question mark or a colon, so they
// are never taken for one.
func (sc *identifierScanner) namesMember(before byte, end int) bool {
	if strings.IndexByte("{;,([", before) < 0 {
		return false
	}
	const space = " \t\r\n"
	after := strings.TrimLeft(sc.source[end:], space)
	after = strings.TrimLeft(strings.TrimPrefix(after, "?"), space)
	return strings.HasPrefix(after, ":")
}

// code scans code from the read position to the end of the source, or, in a
// template literal's substitution, past the brace that closes it.
func (sc *identifierScanner) code(substitution bool) {
	s := sc.source
	identStart := func(r byte) bool {
		return r == '_' || r == '$' || 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || r >= utf8.RuneSelf
	}
	identPart := func(r byte) bool { return identStart(r) || '0' <= r && r <= '9' }
	// A slash divides after a value and starts a regular expression elsewhere.
	value := false
	braces := 0
	// before is the last byte of the code read so far, comments and space
	// left out: zero at the start, a letter after a word.
	var before byte
	if substitution {
		before = '{'
	}
	for sc.pos < len(s) {
		c := s[sc.pos]
		switch {
		case c == '"' || c == '\'':
			for sc.pos++; sc.pos < len(s) && s[sc.pos] != c; sc.pos++ {
				if s[sc.pos] == '\\' {
					sc.pos++
				}
			}
			sc.pos++
			value, before = true, c
		case c == '`':
			sc.pos++
			sc.template()
			value, before = true, c
		case strings.HasPrefix(s[sc.pos:], "//"):
			end := strings.IndexByte(s[sc.pos:], '\n')
			if end < 0 {
				sc.pos = len(s)
				return
			}
			sc.pos += end
		case strings.HasPrefix(s[sc.pos:], "/*"):
			end := strings.Index(s[sc.pos+2:], "*/")
			if end < 0 {
				sc.pos = len(s)
				return
			}
			sc.pos += end + 4
		case c == '/' && !value:
			class := false
			for sc.pos++; sc.pos < len(s) && (class || s[sc.pos] != '/') && s[sc.pos] != '\n'; sc.pos++ {
				switch s[sc.pos] {
				case '\\':
					sc.pos++
				case '[':
					class = true
				case ']':
					class = false
				}
			}
			for sc.pos++; sc.pos < len(s) && identPart(s[sc.pos]); sc.pos++ {
			}
			value, before = true, c
		case identStart(c):
			end := sc.pos + 1
			for end < len(s) && identPart(s[end]) {
				end++
			}
			word := s[sc.pos:end]
			if !sc.typeOnly || !sc.namesMember(before, end) {
				sc.identifiers[word] = true
			}
			value = !regexpKeywords[word]
			// A member may be read-only, and the modifier does not close
			// what the member opens.
			if !sc.typeOnly || word != "readonly" {
				before = 'a'
			}
			sc.pos = end
		case '0' <= c && c <= '9':
			// A number such as 1e5 is not an identifier.
			for sc.pos++; sc.pos < len(s) && (identPart(s[sc.pos]) || s[sc.pos] == '.'); sc.pos++ {
			}
			value, before = true, c
		case c == ')' || c == ']':
			value, before = true, c
			sc.pos++
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			sc.pos++
		case c == '!':
			// Written right after a value, this asserts the value is not
			// null and leaves it one. Anywhere else it negates what follows.
			if !value || strings.IndexByte(" \t\n\r", s[sc.pos-1]) >= 0 {
				value = false
			}
			before = c
			sc.pos++
		case strings.HasPrefix(s[sc.pos:], "++") || strings.HasPrefix(s[sc.pos:], "--"):
			// Postfix, the value stays one; prefix, there was none.
			before = c
			sc.pos += 2
		case c == '{':
			braces++
			value, before = false, c
			sc.pos++
		case c == '}':
			sc.pos++
			if substitution && braces == 0 {
				return
			}
			braces--
			value, before = false, c
		default:
			value, before = false, c
			sc.pos++
		}
	}
}

// template scans a template literal from after its opening backtick past its
// closing one. Its text is not code: a quote or two slashes in it start
// nothing.
func (sc *identifierScanner) template() {
	s := sc.source
	for sc.pos < len(s) {
		switch {
		case s[sc.pos] == '\\':
			sc.pos += 2
		case s[sc.pos] == '`':
			sc.pos++
			return
		case strings.HasPrefix(s[sc.pos:], "${"):
			sc.pos += 2
			sc.code(true)
		default:
			sc.pos++
		}
	}
}

// regexpKeywords are the keywords after which a slash starts a regular
// expression rather than dividing.
var regexpKeywords = map[string]bool{
	"case": true, "delete": true, "do": true, "else": true, "in": true, "instanceof": true, "new": true,
	"of": true, "return": true, "throw": true, "typeof": true, "void": true, "yield": true, "await": true,
}
