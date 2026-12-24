// Package judge lets a running server decide what the generated files of a Go
// type have to accept. It fills the type with values, marshals them, damages
// the JSON a little, and records what the server says about every spelling.
//
// It runs in the process that compiled the types. The package that holds it
// compares the record with the generated TypeScript types and schemas.
package judge

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/befabri/trpcgo"
	"github.com/go-playground/validator/v10"
)

// Type is a Go type under test. It has a name: the generator exports a schema
// for a named input type.
type Type struct {
	Name     string
	typ      reflect.Type
	register func(*trpcgo.Router) error
	texts    []string
	oneWay   bool
}

// OneWay returns the named type T, which Go does not read as it writes it. The
// generated type says what Go sends and the schema what Go reads, so nobody
// can hold one against the other.
func OneWay[T any](texts ...string) Type {
	t := Of[T](texts...)
	t.oneWay = true
	return t
}

// Of returns the named type T. The texts are JSON to judge beside what comes
// from values of the type.
func Of[T any](texts ...string) Type {
	name := reflect.TypeFor[T]().Name()
	return Type{Name: name, typ: reflect.TypeFor[T](), texts: texts, register: func(r *trpcgo.Router) error {
		return trpcgo.Query(r, Procedure, func(_ context.Context, in T) (T, error) { return in, nil })
	}}
}

// Procedure is the path of the one procedure of each generated router. Its
// input and its output are the type under test.
const Procedure = "echo"

// Report is what the server says about each type.
type Report struct {
	Name string
	// Refused is why the router does not register a procedure for the type.
	// Nothing else is set then.
	Refused string
	OneWay  bool // see the function OneWay
	Cases   []Case
	// Least and Most declare the types between which the generated type has to
	// be; see bounds.
	Least, Most string
}

// Case is one JSON text and the server's verdict on it.
type Case struct {
	JSON string
	// Sent reports that encoding/json wrote the text from a value of the type.
	Sent bool
	// Exact reports that the text holds an integer that JavaScript rounds. No
	// client sends it, so it is judged as output alone.
	Exact bool
	// Accepted reports that the server decodes the text and that validator
	// passes the value. Reason holds the error otherwise.
	Accepted bool
	Reason   string
	// Own reports that nothing a schema can know rejects the text: the code of
	// a type that decodes itself, or a rule on such a type.
	Own bool
}

// Run judges each type.
func Run(types []Type) []Report {
	reports := make([]Report, 0, len(types))
	for _, typ := range types {
		if err := typ.register(trpcgo.NewRouter()); err != nil {
			reports = append(reports, Report{Name: typ.Name, Refused: err.Error()})
			continue
		}
		report := Report{Name: typ.Name, OneWay: typ.oneWay, Cases: judge(typ)}
		report.Least, report.Most = bounds(typ.typ)
		reports = append(reports, report)
	}
	return reports
}

// Question asks what the server says about JSON for the type Name.
type Question struct{ Name, JSON string }

// Answer returns the verdict on each question.
func Answer(types []Type, questions []Question) []Case {
	routers := make(map[string]*trpcgo.Router)
	byName := make(map[string]Type)
	for _, typ := range types {
		byName[typ.Name] = typ
	}
	cases := make([]Case, len(questions))
	for i, q := range questions {
		if routers[q.Name] == nil {
			routers[q.Name] = byName[q.Name].server()
		}
		cases[i] = byName[q.Name].verdict(routers[q.Name], q.JSON)
	}
	return cases
}

// Main is the main function of a program that holds random types. Given a
// directory, it writes what [Run] returns to reports.json there. Given
// "answer" and a directory, it answers questions.json there in answers.json.
func Main(types ...Type) {
	if err := run(types, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(types []Type, args []string) error {
	write := func(path string, v any) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return os.WriteFile(path, data, 0o644)
	}
	if args[0] != "answer" {
		return write(filepath.Join(args[0], "reports.json"), Run(types))
	}
	data, err := os.ReadFile(filepath.Join(args[1], "questions.json"))
	if err != nil {
		return err
	}
	var questions []Question
	if err := json.Unmarshal(data, &questions); err != nil {
		return err
	}
	return write(filepath.Join(args[1], "answers.json"), Answer(types, questions))
}

// server returns a router with the procedure of typ and a validator, as an
// application sets one up.
func (typ Type) server() *trpcgo.Router {
	router := trpcgo.NewRouter(trpcgo.WithValidator(trpcgo.StructValidator(validator.New().Struct)),
		trpcgo.WithOnError(func(context.Context, *trpcgo.Error, string) {}))
	if err := typ.register(router); err != nil {
		panic(err) // Run has registered it before
	}
	return router
}

func (typ Type) verdict(router *trpcgo.Router, text string) Case {
	_, err := router.RawCall(context.Background(), Procedure, json.RawMessage(text))
	c := Case{JSON: text, Accepted: err == nil}
	if err != nil {
		c.Reason = strings.ReplaceAll(err.Error(), "\n", "; ")
		// Strict input reads the keys inside an any value as well, which a
		// schema takes as it is.
		c.Own = own(typ.typ, text) || strings.Contains(c.Reason, `key "__proto__" is not allowed`)
	}
	return c
}

const (
	attempts  = 60 // values made to find ones the server accepts
	accepted  = 6  // accepted values kept
	rejected  = 3  // rejected values kept
	mutations = 80 // damaged spellings kept for each type
)

// judge returns the cases of typ. They depend on nothing but the type, and not
// on its name, so that a failure shows again when the type runs alone.
func judge(typ Type) []Case {
	r := rand.New(rand.NewPCG(1, 2))

	router := typ.server()
	var cases []Case
	seen := make(map[string]bool)
	add := func(text string, sent bool, keep func(Case) bool) {
		if seen[text] {
			return
		}
		c := typ.verdict(router, text)
		c.Sent, c.Exact = sent, sent && fromJavaScript(text) != text
		if keep == nil || keep(c) {
			seen[text] = true
			cases = append(cases, c)
		}
	}

	left := map[bool]int{true: accepted, false: rejected}
	null := false
	for range attempts {
		value := reflect.New(typ.typ).Elem()
		fill(value, r, 0)
		text, err := json.Marshal(value.Interface())
		if err != nil {
			continue
		}
		add(string(text), true, func(c Case) bool {
			// One value with a null in it is worth keeping beyond the rest.
			first := !null && c.Accepted && strings.Contains(c.JSON, "null")
			null = null || first
			left[c.Accepted]--
			return first || left[c.Accepted] >= 0
		})
	}
	var damaged []string
	for _, c := range cases {
		if c.Exact {
			damaged = append(damaged, fromJavaScript(c.JSON))
		}
		damaged = append(damaged, damage(fromJavaScript(c.JSON))...)
	}
	r.Shuffle(len(damaged), func(i, j int) { damaged[i], damaged[j] = damaged[j], damaged[i] })
	for _, text := range typ.texts {
		add(text, false, nil)
	}
	kept := len(cases) + mutations
	for _, text := range damaged {
		if len(cases) == kept {
			break
		}
		add(text, false, nil)
	}
	return cases
}
