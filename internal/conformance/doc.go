// Package conformance checks generated files against Go itself. Nobody writes
// down what a schema should accept: for each Go type, encoding/json writes
// values, a router with a real validator reads them back, and the generated
// TypeScript type and schema have to agree with both.
//
//   - What Go sends has to fit the generated type.
//   - What the schema accepts, the server has to accept.
//   - What the generated type allows and the server accepts, the schema has to
//     accept.
//
// The JSON is what Go writes for values of the type, and the same with one
// thing changed. The files are those of the CLI, in both Zod styles.
//
// The package inputs declares types by hand, and the package random makes
// them up from a seed:
//
//	go test . -run TestRandomTypes -seed 7 -types 1000
//
// The types in known are wrong today and have to fail. judge.Open keeps their
// parts out of the random types.
//
// The router judges the analysis of procedure options in the same way: random
// programs pass an output parser around, and the analysis has to find the output
// type that the router has:
//
//	go test . -run TestRandomOptions -seed 7 -programs 200
//
// This is a module of its own, so that the types it needs from other modules
// stay out of the requirements of trpcgo.
package conformance
