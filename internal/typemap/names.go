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

// A goName is the name of a Go type and the path of its package.
type goName struct{ pkgPath, name string }

// A declaredType is a Go type that the generated files declare.
type declaredType struct {
	id string
	goName
}

// uniqueTypeNames assigns a TypeScript name to each of declared, by its id.
// Types that share a name are prefixed with title-cased package path
// segments, from the last segment backwards until the group is distinct, so
// a/models.User and b/models.User become AModelsUser and BModelsUser. A type
// named after a reserved name is prefixed the same way, so wire.Error becomes
// WireError. A prefixed name that still matches another type's name, or a
// reserved one, takes a numeric suffix in the order of declared. So do types of
// one name in a package, which its functions declare, once all others have a
// name. Every name is an identifier TypeScript accepts, as
// [typeScriptIdentifier] makes it.
func uniqueTypeNames(declared []declaredType) map[string]string {
	result := make(map[string]string, len(declared))
	groups := make(map[string][]declaredType)
	for _, t := range declared {
		name := typeScriptIdentifier(t.name)
		groups[name] = append(groups[name], t)
	}
	// A type that keeps its own short name wins over a prefixed one, and both win
	// over the second type of a Go name.
	const prefixed, second = 1, 2
	rank, seen := make(map[string]int), make(map[goName]bool)
	for _, t := range declared {
		if seen[t.goName] {
			rank[t.id] = second
		}
		seen[t.goName] = true
	}
	for name, group := range groups {
		oneName := !slices.ContainsFunc(group, func(t declaredType) bool { return t.goName != group[0].goName })
		if oneName && !reservedTypeNames[name] {
			for _, t := range group {
				result[t.id] = name
			}
			continue
		}
		for depth := 1; ; depth++ {
			candidates := make(map[string]string, len(group))
			owners := make(map[string]goName, len(group)) // by candidate
			distinct, deeper := true, false
			for _, t := range group {
				segments := packageNameSegments(t.pkgPath)
				if depth < len(segments) {
					deeper = true
				}
				candidate := strings.Join(segments[max(0, len(segments)-depth):], "") + name
				candidates[t.id] = candidate
				if owner, taken := owners[candidate]; taken && owner != t.goName {
					distinct = false
				}
				owners[candidate] = t.goName
			}
			if distinct || !deeper {
				for id, candidate := range candidates {
					result[id], rank[id] = candidate, max(rank[id], prefixed)
				}
				break
			}
		}
	}
	ordered := slices.Clone(declared)
	slices.SortStableFunc(ordered, func(a, b declaredType) int { return cmp.Compare(rank[a.id], rank[b.id]) })
	used := maps.Clone(reservedTypeNames)
	for _, t := range ordered {
		// A package prefix can begin with a digit.
		name := typeScriptIdentifier(result[t.id])
		result[t.id] = name
		if !used[name] {
			used[name] = true
			continue
		}
		for n := 2; ; n++ {
			if candidate := name + strconv.Itoa(n); !used[candidate] {
				result[t.id] = candidate
				used[candidate] = true
				break
			}
		}
	}
	return result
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

// typeScriptTypeReferences returns the identifiers a TypeScript type refers
// to: those TypeScriptIdentifiers finds, without the names of object members,
// parameters and tuple labels. In { T: string } the member T is a name of its
// own, whatever else is called T.
func typeScriptTypeReferences(s string) map[string]bool {
	scanner := identifierScanner{source: s, identifiers: make(map[string]bool), typeOnly: true}
	scanner.code(false)
	return scanner.identifiers
}

// rename returns the TypeScript type scope was read from with each
// name that refers to a type declared outside s replaced by what rename
// returns for it. Local names are kept as written unless they would capture
// a type introduced by a replacement.
//
// A name the type declares for a part of itself is not such a reference: the key of
// a mapped type, what infer introduces, and the type parameters of a
// signature. Nor is the name of a member, of a method or of a parameter, a
// name beside a dot, or the value typeof reads. A name in doubt is left as
// written, since a module that does not declare it fails to compile, while a
// name renamed by mistake compiles into another type.
func (scope *typeScope) rename(rename func(string) string) string {
	s, tokens := scope.source, scope.tokens
	replaced := make(map[int]string)
	for i, token := range tokens {
		if scope.refersOutside(i) {
			name := s[token.start:token.end]
			if to := rename(name); to != name {
				replaced[i] = to
			}
		}
	}
	if len(replaced) == 0 {
		return s
	}
	if len(scope.bindings) > 0 {
		scope.avoidCapture(replaced)
	}
	var renamed strings.Builder
	written := 0
	for i, token := range tokens {
		to, ok := replaced[i]
		if !ok {
			continue
		}
		renamed.WriteString(s[written:token.start])
		renamed.WriteString(to)
		written = token.end
	}
	renamed.WriteString(s[written:])
	return renamed.String()
}

// In <Item>(value: T) => Item at T = Item, the parameter of the signature
// must have a fresh name: only the return type refers to it. Rename all
// local bindings of the same name together, so nested scopes and repeated
// infer declarations keep referring to the same types.
func (sc *typeScope) avoidCapture(replaced map[int]string) {
	taken := TypeScriptIdentifiers(sc.source)
	conflict := make(map[string]bool)
	for i, to := range replaced {
		refs := typeScriptTypeReferences(to)
		maps.Copy(taken, refs)
		for _, b := range sc.bindings {
			if b.contains(sc.tokens[i]) && refs[b.name] {
				conflict[b.name] = true
			}
		}
	}
	local := make(map[string]string)
	for _, b := range sc.bindings {
		if !conflict[b.name] {
			continue
		}
		name := local[b.name]
		if name == "" {
			name = "$" + b.name
			for taken[name] {
				name = "$" + name
			}
			taken[name], local[b.name] = true, name
		}
		replaced[b.token] = name
		for i, t := range sc.tokens {
			if b.contains(t) && sc.word(i, b.name) && sc.typeReference(i) {
				replaced[i] = name
			}
		}
	}
}

// blockLineComments returns the TypeScript s with each line comment written
// as a block comment. Generated code is written after a type on its own
// line, where a line comment would take it in.
func blockLineComments(s string) string {
	scanner := identifierScanner{source: s, identifiers: make(map[string]bool), typeOnly: true}
	var blocked strings.Builder
	written := 0
	scanner.lineComment = func(start, end int) {
		blocked.WriteString(s[written:start])
		blocked.WriteString("/*" + strings.ReplaceAll(s[start+2:end], "*/", "* /") + " */")
		written = end
	}
	scanner.code(false)
	blocked.WriteString(s[written:])
	return blocked.String()
}

// A typeToken is a word, a literal or a punctuation mark of a TypeScript
// type. Comments and space are no tokens.
type typeToken struct {
	start, end int
	// kind is wordToken, literalToken or the mark itself.
	kind byte
	// member is set on a word that names an object member, a parameter or a
	// tuple label.
	member bool
}

const (
	wordToken    byte = 'a'
	literalToken byte = '"'
)

// typeTokens returns the tokens of the TypeScript type s. A substitution of
// a template literal is read as a type between braces.
func typeTokens(s string) []typeToken {
	var tokens []typeToken
	scanner := identifierScanner{source: s, identifiers: make(map[string]bool), typeOnly: true}
	scanner.token = func(token typeToken) { tokens = append(tokens, token) }
	scanner.code(false)
	return tokens
}

// A typeScope tells which words of a type refer to a declaration outside it.
type typeScope struct {
	source string
	tokens []typeToken
	// closes holds, for a bracket that opens, the index of the token that
	// closes it, and len(tokens) for any other token and for a bracket left
	// open.
	closes []int
	// parents holds the index of the bracket each token is directly inside,
	// or -1.
	parents  []int
	bindings []typeBinding
	// patterns are the parts of the source that destructure a parameter.
	// Their words name values.
	patterns [][2]int
}

// A typeBinding is a name a type declares, with the part of the source it is
// declared for. The part follows TypeScript's scope for the name, read from
// the brackets, separators and branches around it. Where the two could
// differ it is the larger, so a name in doubt is left as written.
type typeBinding struct {
	name       string
	token      int
	start, end int
}

func (b typeBinding) contains(t typeToken) bool { return b.start <= t.start && t.start < b.end }

func readTypeScope(s string, tokens []typeToken) typeScope {
	scope := typeScope{source: s, tokens: tokens, closes: make([]int, len(tokens)), parents: make([]int, len(tokens))}
	closer := map[byte]byte{'{': '}', '[': ']', '(': ')', '<': '>'}
	var open []int
	for i, token := range tokens {
		scope.closes[i], scope.parents[i] = len(tokens), -1
		if len(open) > 0 {
			scope.parents[i] = open[len(open)-1]
		}
		switch token.kind {
		case '{', '[', '(', '<':
			open = append(open, i)
		case '}', ']', ')', '>':
			// The arrow of a function type closes nothing.
			if token.kind == '>' && i > 0 && tokens[i-1].kind == '=' && tokens[i-1].end == token.start {
				continue
			}
			if last := len(open) - 1; last >= 0 && closer[tokens[open[last]].kind] == token.kind {
				scope.closes[open[last]] = i
				scope.parents[i] = scope.parents[open[last]]
				open = open[:last]
			}
		}
	}
	for i, token := range tokens {
		switch {
		case scope.word(i, "infer") && scope.isWord(i+1) && !token.member && !scope.is(i-1, '.'):
			// Declared for the true branch and for its own constraint: the
			// rest of the extends clause still reads the outer name.
			start, end := scope.trueBranch(i)
			scope.bind(i+1, start, end)
			if scope.word(i+2, "extends") {
				scope.bind(i+1, token.end, scope.constraintEnd(i+2))
			}
		case token.kind == '[' && scope.isWord(i+1) && scope.word(i+2, "in"):
			// The key of a mapped type, declared for the braces around it.
			start, end := scope.extent(scope.parents[i])
			scope.bind(i+1, start, end)
		case scope.typeParameters(i):
			end := scope.signatureEnd(i)
			declares := true
			for j := i + 1; j < scope.closes[i]; j++ {
				if scope.parents[j] != i {
					continue
				}
				modifier := scope.word(j, "const") || scope.word(j, "in") || scope.word(j, "out")
				switch {
				case tokens[j].kind == ',':
					declares = true
				case declares && modifier && scope.isWord(j+1) && scope.parents[j+1] == i:
				case declares && tokens[j].kind == wordToken:
					scope.bind(j, token.start, end)
					declares = false
				default:
					declares = false
				}
			}
		case scope.parameterPattern(i):
			_, end := scope.extent(i)
			scope.patterns = append(scope.patterns, [2]int{token.start, end})
		}
	}
	return scope
}

func (sc *typeScope) is(i int, kind byte) bool {
	return i >= 0 && i < len(sc.tokens) && sc.tokens[i].kind == kind
}

func (sc *typeScope) isWord(i int) bool { return sc.is(i, wordToken) }

func (sc *typeScope) word(i int, text string) bool {
	return sc.isWord(i) && sc.source[sc.tokens[i].start:sc.tokens[i].end] == text
}

// mappedOperand reports whether word i is T in [K in keyof T]. The
// operand can be parenthesized. A longer type such as T[] is different.
func (sc *typeScope) mappedOperand(i int) bool {
	left, right := i-1, i+1
	skipParens := func() {
		for sc.is(left, '(') && sc.closes[left] == right {
			left--
			right++
		}
	}
	skipParens()
	if !sc.word(left, "keyof") {
		return false
	}
	left--
	skipParens()
	return sc.word(left, "in") && (sc.is(right, ']') || sc.word(right, "as"))
}

// conditionalOperand reports whether word i alone is the type a conditional
// type tests, as T in T extends U ? X : Y. TypeScript distributes such a
// type over a union when T is a type parameter. The operand can be
// parenthesized. A longer type such as T[] or keyof T is different.
func (sc *typeScope) conditionalOperand(i int) bool {
	left, right := i-1, i+1
	for sc.is(left, '(') && sc.closes[left] == right {
		left--
		right++
	}
	if !sc.word(right, "extends") || sc.constrains(right) {
		return false
	}
	// Nothing else stands before the extends in its clause.
	switch {
	case left < 0 || left == sc.parents[right]:
		return true
	case sc.separates(left) || sc.is(left, '?') || sc.is(left, ':'):
		return true
	}
	// The arrow before the type a function returns.
	return sc.is(left, '>') && sc.is(left-1, '=') && sc.tokens[left-1].end == sc.tokens[left].start
}

// typeParameters reports whether token i opens the type parameters of a
// signature. In a type, only they are followed by a parameter list.
func (sc *typeScope) typeParameters(i int) bool {
	return sc.is(i, '<') && sc.is(sc.closes[i]+1, '(')
}

// extent returns the part of the source inside the bracket at token i, and
// the whole source for -1 or a bracket left open.
func (sc *typeScope) extent(i int) (start, end int) {
	if i < 0 {
		return 0, len(sc.source)
	}
	if sc.closes[i] == len(sc.tokens) {
		return sc.tokens[i].start, len(sc.source)
	}
	return sc.tokens[i].start, sc.tokens[sc.closes[i]].start
}

// signatureEnd returns where the signature ends whose type parameters open
// at token i: at the separator that ends its element or member, or where the
// conditional type it stands in moves on. That is the first branch when the
// conditional type tests the signature, and the false branch when the
// signature is the true one.
func (sc *typeScope) signatureEnd(i int) int {
	parent := sc.parents[i]
	_, end := sc.extent(parent)
	tested := sc.afterExtends(i)
	j := sc.closes[sc.closes[i]+1] + 1
	if sc.is(j, ':') {
		// The colon before the type a method returns.
		j++
	}
	depth := 0
	for ; j < len(sc.tokens) && sc.tokens[j].start < end; j++ {
		switch {
		case sc.parents[j] != parent:
		case sc.separates(j):
			return sc.tokens[j].start
		case sc.branches(j):
			if tested && depth == 0 {
				return sc.tokens[j].start
			}
			depth++
		case sc.is(j, ':'):
			if depth == 0 {
				return sc.tokens[j].start
			}
			depth--
		}
	}
	return end
}

// constraintEnd returns where the constraint ends that follows the extends
// at token i: at the separator or the branch that ends it, or with the
// bracket it stands in.
func (sc *typeScope) constraintEnd(i int) int {
	parent := sc.parents[i]
	_, end := sc.extent(parent)
	for j := i + 1; j < len(sc.tokens) && sc.tokens[j].start < end; j++ {
		if sc.parents[j] == parent && (sc.separates(j) || sc.is(j, '?') || sc.is(j, ':')) {
			return sc.tokens[j].start
		}
	}
	return end
}

// trueBranch returns the true branch of the conditional type whose extends
// clause holds the infer at token i, any number of brackets around it. It
// returns the source from the infer on when it finds no such type.
func (sc *typeScope) trueBranch(i int) (start, end int) {
	for at := i; ; at = sc.parents[at] {
		bracket := sc.parents[at]
		if sc.afterExtends(at) {
			_, limit := sc.extent(bracket)
			after := at + 1
			if sc.closes[at] < len(sc.tokens) {
				after = sc.closes[at] + 1
			}
			start, depth := -1, 0
		scan:
			for j := after; j < len(sc.tokens) && sc.tokens[j].start < limit; j++ {
				switch {
				case sc.parents[j] != bracket:
				case sc.separates(j):
					limit = sc.tokens[j].start
					break scan
				case sc.branches(j):
					if depth == 0 {
						start = sc.tokens[j].start
					}
					depth++
				case sc.is(j, ':'):
					if depth == 0 {
						break scan
					}
					if depth--; depth == 0 {
						return start, sc.tokens[j].start
					}
				}
			}
			if start >= 0 {
				return start, limit
			}
		}
		if bracket < 0 {
			return sc.tokens[i].start, len(sc.source)
		}
	}
}

// separates reports whether token i ends an element or a member of the
// bracket it is directly inside.
func (sc *typeScope) separates(i int) bool { return sc.is(i, ',') || sc.is(i, ';') }

// branches reports whether token i is the question mark of a conditional
// type. The other question mark makes what precedes it optional: a colon, a
// separator or a closing bracket follows it, or the parameters of an
// optional method, which no extends precedes.
func (sc *typeScope) branches(i int) bool {
	if !sc.is(i, '?') || i+1 >= len(sc.tokens) || strings.IndexByte(":,;)]}", sc.tokens[i+1].kind) >= 0 {
		return false
	}
	if sc.is(i+1, '(') || sc.typeParameters(i+1) {
		return sc.afterExtends(i)
	}
	return true
}

// elseColon reports whether the colon at token i comes before the false
// branch of a conditional type. Any other colon follows the name of a
// member, a parameter or a label, or comes before the type a method returns.
func (sc *typeScope) elseColon(i int) bool {
	bracket := sc.parents[i]
	closed := 0
	for j := i - 1; j > bracket; j-- {
		switch {
		case sc.parents[j] != bracket:
		case sc.separates(j):
			return false
		case sc.is(j, ':'):
			closed++
		case sc.branches(j):
			if closed == 0 {
				return true
			}
			closed--
		}
	}
	return false
}

// afterExtends reports whether token i comes after the extends of a
// conditional type, directly inside the same bracket and with no branch or
// separator between them: it stands in the extends clause, or ends it.
func (sc *typeScope) afterExtends(i int) bool {
	bracket := sc.parents[i]
	for j := i - 1; j > bracket; j-- {
		if sc.parents[j] != bracket {
			continue
		}
		if sc.separates(j) || sc.is(j, '?') || sc.is(j, ':') {
			return false
		}
		if sc.word(j, "extends") {
			return !sc.constrains(j)
		}
	}
	return false
}

// constrains reports whether the extends at token i gives a type parameter
// its constraint: it follows the name that infer or a signature declares.
func (sc *typeScope) constrains(i int) bool {
	if sc.isWord(i-1) && sc.word(i-2, "infer") {
		return true
	}
	bracket := sc.parents[i]
	if bracket < 0 || !sc.typeParameters(bracket) {
		return false
	}
	for j := i - 1; j > bracket && !sc.is(j, ','); j-- {
		if !sc.isWord(j) || sc.word(j, "extends") {
			return false
		}
	}
	return true
}

// parameterPattern reports whether the bracket at token i destructures a
// parameter: it opens a parameter, and the colon before the parameter's type
// follows it.
func (sc *typeScope) parameterPattern(i int) bool {
	if !sc.is(i, '{') && !sc.is(i, '[') || !sc.is(sc.parents[i], '(') {
		return false
	}
	if i-1 != sc.parents[i] && !sc.is(i-1, ',') {
		return false
	}
	colon := sc.closes[i] + 1
	if sc.is(colon, '?') {
		colon++
	}
	return sc.is(colon, ':') && !sc.elseColon(colon)
}

func (sc *typeScope) bind(i, start, end int) {
	name := sc.source[sc.tokens[i].start:sc.tokens[i].end]
	sc.bindings = append(sc.bindings, typeBinding{name: name, token: i, start: start, end: end})
}

// refersOutside reports whether token i is a word that refers to a type the
// source does not declare.
func (sc *typeScope) refersOutside(i int) bool {
	if !sc.typeReference(i) {
		return false
	}
	for _, binding := range sc.bindings {
		if binding.contains(sc.tokens[i]) && sc.word(i, binding.name) {
			return false
		}
	}
	return true
}

func (sc *typeScope) typeReference(i int) bool {
	token := sc.tokens[i]
	if token.kind != wordToken || token.member {
		return false
	}
	// A name beside a dot is a namespace or its member. typeof and asserts
	// are followed by a value, is follows one, and infer declares its name.
	if sc.is(i-1, '.') || sc.is(i+1, '.') || sc.word(i-1, "typeof") || sc.word(i-1, "asserts") || sc.word(i+1, "is") || sc.word(i-1, "infer") {
		return false
	}
	// A parameter list follows the name of a method, not a type.
	next := i + 1
	if sc.is(next, '?') && !sc.branches(next) {
		next++
	}
	if sc.is(next, '(') || sc.typeParameters(next) {
		return false
	}
	// A colon follows a name, unless it comes after a true branch.
	if sc.is(next, ':') && !sc.elseColon(next) {
		return false
	}
	for _, pattern := range sc.patterns {
		if pattern[0] <= token.start && token.start < pattern[1] {
			return false
		}
	}
	return true
}

type identifierScanner struct {
	source      string
	pos         int
	identifiers map[string]bool
	// typeOnly reads the source as a type and leaves out the names that
	// refer to nothing.
	typeOnly bool
	// token, when set, receives each token of the code.
	token func(typeToken)
	// lineComment, when set, receives each line comment, without the line
	// break that ends it.
	lineComment func(start, end int)
}

func (sc *identifierScanner) emit(start, end int, kind byte) {
	if sc.token != nil {
		sc.token(typeToken{start: start, end: end, kind: kind})
	}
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
			start := sc.pos
			for sc.pos++; sc.pos < len(s) && s[sc.pos] != c; sc.pos++ {
				if s[sc.pos] == '\\' {
					sc.pos++
				}
			}
			sc.pos = min(sc.pos+1, len(s))
			sc.emit(start, sc.pos, literalToken)
			value, before = true, c
		case c == '`':
			sc.emit(sc.pos, sc.pos+1, literalToken)
			sc.pos++
			sc.template()
			value, before = true, c
		case strings.HasPrefix(s[sc.pos:], "//"):
			end := strings.IndexAny(s[sc.pos:], "\n\r\u2028\u2029")
			if end < 0 {
				end = len(s) - sc.pos
			}
			if sc.lineComment != nil {
				sc.lineComment(sc.pos, sc.pos+end)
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
			start := sc.pos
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
			sc.pos = min(sc.pos, len(s))
			sc.emit(start, sc.pos, literalToken)
			value, before = true, c
		case c >= utf8.RuneSelf && spaceWidth(s[sc.pos:]) > 0:
			sc.pos += spaceWidth(s[sc.pos:])
		case identStart(c):
			end := sc.pos + 1
			for end < len(s) && identPart(s[end]) && (s[end] < utf8.RuneSelf || spaceWidth(s[end:]) == 0) {
				end++
			}
			word := s[sc.pos:end]
			member := sc.typeOnly && sc.namesMember(before, end)
			if !member {
				sc.identifiers[word] = true
			}
			if sc.token != nil {
				sc.token(typeToken{start: sc.pos, end: end, kind: wordToken, member: member})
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
			start := sc.pos
			for sc.pos++; sc.pos < len(s) && (identPart(s[sc.pos]) || s[sc.pos] == '.'); sc.pos++ {
			}
			sc.emit(start, sc.pos, literalToken)
			value, before = true, c
		case c == ')' || c == ']':
			sc.emit(sc.pos, sc.pos+1, c)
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
			sc.emit(sc.pos, sc.pos+1, c)
			before = c
			sc.pos++
		case strings.HasPrefix(s[sc.pos:], "..."):
			// What follows a spread or rest element is read as if the dots
			// were absent, so before is kept.
			value = false
			sc.pos += 3
		case strings.HasPrefix(s[sc.pos:], "++") || strings.HasPrefix(s[sc.pos:], "--"):
			// Postfix, the value stays one; prefix, there was none.
			sc.emit(sc.pos, sc.pos+2, c)
			before = c
			sc.pos += 2
		case c == '{':
			sc.emit(sc.pos, sc.pos+1, c)
			braces++
			value, before = false, c
			sc.pos++
		case c == '}':
			sc.emit(sc.pos, sc.pos+1, c)
			sc.pos++
			if substitution && braces == 0 {
				return
			}
			braces--
			value, before = false, c
		default:
			sc.emit(sc.pos, sc.pos+1, c)
			value, before = false, c
			sc.pos++
		}
	}
}

// spaceWidth returns the length in bytes of the white space or line break
// that starts s, as TypeScript reads one outside ASCII, or 0.
func spaceWidth(s string) int {
	r, width := utf8.DecodeRuneInString(s)
	if unicode.IsSpace(r) || r == '\u200b' || r == '\ufeff' {
		return width
	}
	return 0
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
			sc.emit(sc.pos, sc.pos+2, '{')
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
