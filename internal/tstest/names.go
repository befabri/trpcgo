package tstest

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Names reads what the locked TypeScript release reserves: the keywords it
// rejects as the name of a type, and the global types its ECMAScript
// libraries declare, lib.esnext and the libraries it references.
func Names(ctx context.Context) (keywords, globals []string, err error) {
	modules, err := installedModules()
	if err != nil {
		return nil, nil, err
	}
	if keywords, err = typeNameKeywords(ctx, modules); err != nil {
		return nil, nil, err
	}
	if globals, err = libraryGlobalTypes(modules); err != nil {
		return nil, nil, err
	}
	return keywords, globals, nil
}

// typeNameKeywords declares and references a type named after each keyword
// in the scanner's table, one module each, and keeps the keywords the
// compiler rejects. tsc skips semantic checks while any file has a syntax
// error, so it compiles again without the rejected modules until none fails.
func typeNameKeywords(ctx context.Context, modules string) ([]string, error) {
	list := exec.CommandContext(ctx, "node", "--input-type=module", "-e",
		`const { textToKeywordObj } = await import("typescript/unstable/ast/scanner"); process.stdout.write(JSON.stringify(Object.keys(textToKeywordObj)));`)
	list.Dir = filepath.Dir(modules)
	out, err := list.Output()
	if err != nil {
		return nil, fmt.Errorf("reading TypeScript keywords: %w", err)
	}
	var candidates []string
	if err := json.Unmarshal(out, &candidates); err != nil {
		return nil, fmt.Errorf("reading TypeScript keywords: %w", err)
	}
	dir, err := os.MkdirTemp("", "tstest-keywords-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	for i, word := range candidates {
		source := fmt.Sprintf("export interface %s { id: string }\nexport type Use = { x: %s };\n", word, word)
		if err := os.WriteFile(filepath.Join(dir, "k"+strconv.Itoa(i)+".ts"), []byte(source), 0o644); err != nil {
			return nil, err
		}
	}
	failing := regexp.MustCompile(`(?m)^k(\d+)\.ts\(`)
	rejected := make(map[string]bool)
	for {
		args := []string{"--noEmit", "--strict", "--target", "ES2022", "--module", "ES2022", "--moduleResolution", "bundler"}
		for i, word := range candidates {
			if !rejected[word] {
				args = append(args, "k"+strconv.Itoa(i)+".ts")
			}
		}
		compile := exec.CommandContext(ctx, filepath.Join(modules, ".bin", "tsc"), args...)
		compile.Dir = dir
		out, err := compile.CombinedOutput()
		if err == nil {
			break
		}
		matches := failing.FindAllStringSubmatch(string(out), -1)
		if len(matches) == 0 {
			return nil, fmt.Errorf("compiling keyword probes: %w\n%s", err, out)
		}
		for _, match := range matches {
			i, _ := strconv.Atoi(match[1])
			rejected[candidates[i]] = true
		}
	}
	return slices.Sorted(maps.Keys(rejected)), nil
}

// IdentifierRanges returns the code points the locked TypeScript release
// accepts in an identifier, as sorted inclusive ranges. Those in start may
// begin an identifier, and those in continues may only follow. The ranges
// come from the scanner's tables, and it returns them only if the compiler
// agrees with them.
func IdentifierRanges(ctx context.Context) (start, continues []rune, err error) {
	modules, err := installedModules()
	if err != nil {
		return nil, nil, err
	}
	list := exec.CommandContext(ctx, "node", "--input-type=module", "-e", `
const { isIdentifierStart, isIdentifierPart } = await import("typescript/unstable/ast/scanner");
const ranges = (test) => {
  const out = [];
  let low = -1;
  for (let point = 0; point <= 0x110000; point++) {
    const ok = point <= 0x10FFFF && test(point);
    if (ok && low < 0) low = point;
    if (!ok && low >= 0) { out.push(low, point - 1); low = -1; }
  }
  return out;
};
process.stdout.write(JSON.stringify({
  start: ranges((point) => isIdentifierStart(point)),
  continues: ranges((point) => isIdentifierPart(point) && !isIdentifierStart(point)),
}));`)
	list.Dir = filepath.Dir(modules)
	out, err := list.Output()
	if err != nil {
		return nil, nil, fmt.Errorf("reading TypeScript identifier tables: %w", err)
	}
	var tables struct{ Start, Continues []rune }
	if err := json.Unmarshal(out, &tables); err != nil {
		return nil, nil, fmt.Errorf("reading TypeScript identifier tables: %w", err)
	}
	if len(tables.Start) == 0 || len(tables.Start)%2 != 0 || len(tables.Continues)%2 != 0 {
		return nil, nil, fmt.Errorf("reading TypeScript identifier tables: %d start and %d continue bounds", len(tables.Start), len(tables.Continues))
	}
	if err := compileIdentifierProbes(ctx, modules, tables.Start, tables.Continues); err != nil {
		return nil, nil, err
	}
	return tables.Start, tables.Continues, nil
}

// compileIdentifierProbes returns an error unless the compiler accepts a
// type name holding each code point the tables list, rejects one holding
// each code point that borders a range, and rejects one that begins with
// each code point in continues.
func compileIdentifierProbes(ctx context.Context, modules string, start, continues []rune) error {
	dir, err := os.MkdirTemp("", "tstest-identifiers-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	listed := func(ranges []rune, point rune) bool {
		for i := 0; i < len(ranges); i += 2 {
			if ranges[i] <= point && point <= ranges[i+1] {
				return true
			}
		}
		return false
	}
	var valid, invalid strings.Builder
	rejected := 0
	reject := func(name string) {
		rejected++
		fmt.Fprintf(&invalid, "type %s = 0;\n", name)
	}
	for i := 0; i < len(start); i += 2 {
		for point := start[i]; point <= start[i+1]; point++ {
			fmt.Fprintf(&valid, "type %c_%X = 0;\n", point, point)
		}
	}
	for i := 0; i < len(continues); i += 2 {
		for point := continues[i]; point <= continues[i+1]; point++ {
			fmt.Fprintf(&valid, "type _%c_%X = 0;\n", point, point)
			reject(fmt.Sprintf("%c_%X", point, point))
		}
	}
	for _, ranges := range [][]rune{start, continues} {
		for i := 0; i < len(ranges); i += 2 {
			for _, point := range []rune{ranges[i] - 1, ranges[i+1] + 1} {
				// ASCII punctuation, surrogates and line separators would
				// change how the rest of the probe file reads.
				if point < 0x80 || point > 0x10FFFF || 0xD800 <= point && point <= 0xDFFF || point == 0x2028 || point == 0x2029 {
					continue
				}
				if !listed(start, point) && !listed(continues, point) {
					reject(fmt.Sprintf("_%c_%X", point, point))
				}
			}
		}
	}
	for name, source := range map[string]string{"valid.ts": valid.String(), "invalid.ts": invalid.String()} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0o644); err != nil {
			return err
		}
	}
	compile := func(file string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, filepath.Join(modules, ".bin", "tsc"), "--noEmit", "--target", "ESNext", file)
		cmd.Dir = dir
		return cmd.CombinedOutput()
	}
	if out, err := compile("valid.ts"); err != nil {
		return fmt.Errorf("the compiler rejects identifiers its scanner tables allow: %w\n%.2000s", err, out)
	}
	out, _ := compile("invalid.ts")
	failed := make(map[string]bool)
	for _, match := range regexp.MustCompile(`(?m)^invalid\.ts\((\d+),`).FindAllSubmatch(out, -1) {
		failed[string(match[1])] = true
	}
	for line := 1; line <= rejected; line++ {
		if !failed[strconv.Itoa(line)] {
			return fmt.Errorf("the compiler accepts line %d of the identifiers its scanner tables reject:\n%s", line, strings.SplitN(invalid.String(), "\n", line+1)[line-1])
		}
	}
	return nil
}

var (
	libReference = regexp.MustCompile(`^/// <reference lib="([^"]+)" />`)
	libType      = regexp.MustCompile(`^(?:declare )?(?:interface|type|class|namespace|enum) ([A-Za-z_$][\w$]*)`)
)

func libraryGlobalTypes(modules string) ([]string, error) {
	// TypeScript 7 ships its libraries in the package for the platform.
	dirs, err := filepath.Glob(filepath.Join(modules, "@typescript", "typescript-*", "lib"))
	if err != nil || len(dirs) == 0 {
		return nil, fmt.Errorf("no TypeScript library directory under %s", modules)
	}
	names := make(map[string]bool)
	visited := make(map[string]bool)
	var visit func(string) error
	visit = func(lib string) error {
		if visited[lib] {
			return nil
		}
		visited[lib] = true
		file, err := os.Open(filepath.Join(dirs[0], "lib."+lib+".d.ts"))
		if err != nil {
			return err
		}
		defer func() { _ = file.Close() }()
		var references []string
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			line := scanner.Text()
			if match := libReference.FindStringSubmatch(line); match != nil {
				references = append(references, match[1])
			} else if match := libType.FindStringSubmatch(line); match != nil && !strings.HasPrefix(match[1], "$") {
				names[match[1]] = true
			}
		}
		if err := scanner.Err(); err != nil {
			return err
		}
		for _, reference := range references {
			if err := visit(reference); err != nil {
				return err
			}
		}
		return nil
	}
	if err := visit("esnext"); err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(names)), nil
}
