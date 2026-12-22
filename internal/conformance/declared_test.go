package conformance

import (
	"slices"
	"testing"

	"github.com/befabri/trpcgo/internal/conformance/inputs"
	"github.com/befabri/trpcgo/internal/conformance/judge"
)

// TestDeclaredTypes checks the types that Go programs use most and those that
// the generated files once got wrong. The types in known have to fail.
func TestDeclaredTypes(t *testing.T) {
	dir := t.TempDir()
	reports, err := judge.Run(dir, inputs.Types())
	if err != nil {
		t.Fatal(err)
	}
	failures := make(map[string][]failure)
	for _, f := range check(t, dir, "inputs", reports, func(q []judge.Question) []judge.Case { return judge.Answer(inputs.Types(), q) }) {
		failures[f.typ] = append(failures[f.typ], f)
	}
	for _, report := range reports {
		t.Run(report.Name, func(t *testing.T) {
			issue, expected := known[report.Name]
			found := failures[report.Name]
			switch {
			case report.Refused != "":
				t.Errorf("the router refuses the type: %s", report.Refused)
			case len(found) > 0 && expected:
				t.Logf("known issue %d: %d disagreements, such as\n%v", issue, len(found), found[0])
			case len(found) == 0 && expected:
				t.Errorf("known issue %d no longer shows. Remove %s from known, close the issue in known-issues.md, and remove its gap from judge.Open if there is one", issue, report.Name)
			}
			if !expected {
				for _, f := range found {
					t.Error(f)
				}
			}
		})
	}
	for name := range known {
		if !slices.ContainsFunc(reports, func(r judge.Report) bool { return r.Name == name }) {
			t.Errorf("known lists %s, which is no input", name)
		}
	}
}
