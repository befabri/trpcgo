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
