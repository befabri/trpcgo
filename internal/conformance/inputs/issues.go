package inputs

import (
	"encoding/json"
	"math/rand"
	randv2 "math/rand/v2"
	"time"

	"github.com/befabri/trpcgo/internal/conformance/judge"
)

var all []judge.Type

func add(types ...judge.Type) { all = append(all, types...) }

// Types returns every input of this package.
func Types() []judge.Type { return all }

func init() {
	add(
		judge.Of[RequiredAnyInput](`{"any":null,"raw":1,"list":[1],"byName":{"a":1},"pair":[1,2]}`, `{"any":1,"raw":null,"list":[1],"byName":{"a":1},"pair":[1,2]}`,
			`{"any":1,"raw":1,"list":[null],"byName":{"a":1},"pair":[1,2]}`, `{"any":1,"raw":1,"list":[1],"byName":{"a":null},"pair":[1,2]}`, `{"any":1,"raw":1,"list":[1],"byName":{"a":1},"pair":[1,null]}`),
		judge.Of[JSONEmbedInput](`{"id":1,"name":"a"}`, `{"Base":{"id":1},"name":"a"}`),
		judge.Of[ProtoKeysInput](`{"counts":{"__proto__":1},"mails":{}}`, `{"counts":{"a":1},"mails":{"__proto__":"no mail"}}`, `{"counts":{"a":1},"mails":{"__proto__":"me@example.com"}}`),
		judge.Of[QuotedNumberInput](`{"a":"null"}`, `{"a":"12"}`, `{"a":"x"}`),
		judge.Of[EmailNumberInput](`{"age":0}`, `{"age":12}`),
		judge.Of[HiddenPointerInput](`{"id":1,"name":"a"}`, `{"name":"a"}`),
		judge.Of[StampInput](`{"at":{},"other":{}}`), judge.Of[StampOmitInput](`{"maybe":{}}`), judge.Of[StampSetInput](`{"set":{}}`),
		judge.Of[StampSameInput](`{"at":{},"same":{}}`), judge.Of[StampOtherInput](`{"at":{},"other":{}}`),
		judge.Of[TwoRandsInput](`{"old":{},"new":{}}`), judge.Of[HiddenAliasInput](`{"now":{"a":"b"}}`), judge.Of[OrderedListsInput](`{"any":[],"texts":[]}`),
		judge.Of[RecordParameterInput](), judge.Of[ShadowingParameterInput](), judge.Of[PromotedParameterInput](),
		judge.Of[UintptrKeysInput](`{"by":{"1":"a"}}`, `{"by":{"-1":"a"}}`),
		judge.Of[NamedInstanceInput](),
		judge.Of[ConstantKeysInput](`{"values":{"values":{"eu":true}}}`, `{"values":{"values":{}}}`),
		judge.Of[NilElementsInput](), judge.Of[NilNodesInput](),
		judge.Of[BigIntegersInput](`{"i":4611686018427387904,"u":9223372036854775808,"n":[9007199254740993]}`, `{"i":9223372036854774784,"u":18446744073709549568,"n":[]}`,
			`{"i":9223372036854775808,"u":1,"n":[]}`, `{"i":1,"u":18446744073709551616,"n":[]}`, `{"i":-9223372036854777856,"u":1,"n":[]}`),
		judge.Of[OmittedStructInput](`{"address":{"street":""},"name":"a"}`, `{"address":{"street":"a"},"name":"a"}`, `{"address":{"street":"","city":"b"},"name":"a"}`),
		judge.Of[MissingStructInput](`{}`, `{"address":{"street":"a"}}`),
		judge.Of[PairOfListsInput](`[]`, `[null,null]`, `[["a"],null]`, `[["a"]]`),
		judge.Of[PairOfRulesInput](`[]`, `[null,null]`, `[[{"id":1}],null]`, `[[{"id":0}]]`), judge.Of[PairsInput](`[[]]`, `[[null,null]]`),
		judge.Of[StructOnlyRingInput](), judge.Of[StructOnlyPairInput](),
		judge.Of[BytesBehindTagInput](),
		judge.Of[SharedAliasInput](),
		judge.Of[PointerBaseInput](`{"n":1}`, `{"id":1,"m":"a","n":1}`),
		judge.Of[ShadowedRuleInput](`{"f":"","g":"abc"}`),
		judge.OneWay[DefinedPointerInput](`{"raw":"AQI="}`, `{"raw":{"a":1}}`, `{"raw":[1,2]}`),
		judge.Of[AliasListInput](`[{"id":0}]`, `[{"id":1}]`), judge.Of[AliasMapInput](`{"a":{"id":0}}`),
		judge.Of[AliasGridInput](`[[{"id":0}]]`), judge.Of[AliasPointersInput](`[{"id":0}]`, `[null]`), judge.Of[AliasPairInput](`[{"id":1},{"id":0}]`, `[{"id":1},{"id":1}]`),
		judge.Of[AliasChainInput](`[{"id":0}]`), judge.Of[AliasMapsInput](`[{"a":{"id":0}}]`),
		judge.Of[ComparedZeroInput](`{}`, `{"i":2}`, `{"i":1,"f":1.5}`, `{"e":0}`),
	)
}

// RequiredAnyInput: null is the zero value of an interface.
type RequiredAnyInput struct {
	Any    any             `json:"any" validate:"required"`
	Raw    json.RawMessage `json:"raw" validate:"required"`
	List   []any           `json:"list" validate:"dive,required"`
	ByName map[string]any  `json:"byName" validate:"dive,required"`
	Pair   [2]any          `json:"pair" validate:"dive,required"`
}

type Base struct {
	ID int `json:"id" validate:"min=1"`
}

// JSONEmbedInput: encoding/json/v2 has an option for what embedding does.
type JSONEmbedInput struct {
	Base Base   `json:",embed"`
	Name string `json:"name"`
}

// ProtoKeysInput: Zod drops the key __proto__ of a record.
type ProtoKeysInput struct {
	Counts map[string]int    `json:"counts" validate:"min=1"`
	Mails  map[string]string `json:"mails" validate:"dive,email"`
}

type QuotedNumberInput struct {
	A json.Number `json:"a,string" validate:"omitempty,numeric"`
}

// EmailNumberInput: no number is an email address.
type EmailNumberInput struct {
	Age int `json:"age" validate:"email"`
}

type hidden struct {
	ID int `json:"id"`
}

// HiddenPointerInput: reflect cannot set an unexported embedded pointer.
type HiddenPointerInput struct {
	*hidden
	Name string `json:"name"`
}

// Stamp is defined from time.Time and has none of its methods.
type Stamp time.Time

type StampInput struct {
	At    Stamp `json:"at"`
	Other Stamp `json:"other"`
}

type StampOmitInput struct {
	Maybe Stamp `json:"maybe" validate:"omitempty,required"`
}

type StampSetInput struct {
	Set Stamp `json:"set" validate:"required"`
}

type StampOtherInput struct {
	At    Stamp `json:"at"`
	Other Stamp `json:"other" validate:"nefield=At"`
}

type StampSameInput struct {
	At   Stamp `json:"at"`
	Same Stamp `json:"same" validate:"eqfield=At"`
}

// TwoRandsInput has two types that print as rand.Rand.
type TwoRandsInput struct {
	Old rand.Rand   `json:"old"`
	New randv2.Rand `json:"new" validate:"nefield=Old"`
}

type AliasOfFree = Free

// HiddenAliasInput compares a struct with an alias of its type.
type HiddenAliasInput struct {
	Was AliasOfFree `json:"-"`
	Now Free        `json:"now" validate:"eqfield=Was"`
}

// OrderedListsInput: validator compares []string with []interface {} here.
type OrderedListsInput struct {
	Any   []any    `json:"any"`
	Texts []string `json:"texts" validate:"ltfield=Any"`
}

// RecordOf has a type parameter named as a TypeScript type its fields need.
type RecordOf[Record any] struct {
	Values map[string]Record `json:"values"`
}

type RecordParameterInput struct {
	Of RecordOf[int] `json:"of"`
}

type T struct {
	Name string `json:"name"`
}

type TheT = T

// Shadowing has a type parameter named as a type its fields need.
type Shadowing[T any] struct {
	Own   T    `json:"own"`
	Other TheT `json:"other"`
	Tag   any  `json:"tag" tstype:"T"`
}

type ShadowingParameterInput struct {
	Of Shadowing[int] `json:"of"`
}

type Promoted[V any] struct {
	Field any `json:"field" tstype:"{ ext: T; own: V }"`
}

type Promotes[T any] struct {
	Promoted[[]T]
	Mine T `json:"mine"`
}

type PromotedParameterInput struct {
	Of Promotes[int] `json:"of"`
}

type UintptrKeysInput struct {
	By map[uintptr]string `json:"by"`
}

type TaggedBox[V any] struct {
	Data any `json:"data" tstype:"Array<V>"`
}

type NamedBox TaggedBox[string]

type OtherBox[W any] TaggedBox[W]

// NamedInstanceInput: go/types does not tell which instance a type was
// defined from, and the tag names its parameter.
type NamedInstanceInput struct {
	Named NamedBox      `json:"named"`
	Other OtherBox[int] `json:"other"`
}

type Region string

const (
	EU Region = "eu"
	US Region = "us"
)

type StringKeyed[K ~string, V any] struct {
	Values map[K]V `json:"values"`
}

type ConstantKeysInput struct {
	Values StringKeyed[Region, bool] `json:"values"`
	Direct map[Region]bool           `json:"direct,omitempty"`
}

type NilElementsInput struct {
	List   []*int              `json:"list"`
	ByName map[string]*string  `json:"byName"`
	Lists  []*[]string         `json:"lists"`
	Rules  []*int              `json:"rules" validate:"dive,omitempty,min=2"`
	Set    []*int              `json:"set" validate:"dive,required"`
	Of     PointerList[*int8]  `json:"of"`
	Deep   map[string][]*Point `json:"deep"`
}

type PointerList[E any] struct {
	List []E `json:"list"`
}

type Point struct {
	X int `json:"x"`
}

type NilNode struct {
	Next  map[string]*NilNode `json:"next"`
	Nodes []*NilNode          `json:"nodes"`
}

type NilNodesInput struct {
	Root NilNode `json:"root"`
}

// BigIntegersInput: from 1<<53 on JavaScript holds some integers alone, and
// Go decodes what it writes for them.
type BigIntegersInput struct {
	I int64   `json:"i"`
	U uint64  `json:"u"`
	N []int64 `json:"n"`
}

type Address struct {
	Street string `json:"street" validate:"required"`
	City   string `json:"city,omitempty"`
}

// OmittedStructInput: omitempty skips a struct with nothing set.
type OmittedStructInput struct {
	Address Address `json:"address" validate:"omitempty"`
	Name    string  `json:"name"`
}

// MissingStructInput: a client that leaves the address out sends an empty
// one.
type MissingStructInput struct {
	Address Address `json:"address,omitzero"`
}

// PairOfListsInput is an array whose zero value holds null.
type PairOfListsInput [2]*Strings

type Strings []string

// PairOfRulesInput is one whose elements have rules.
type PairOfRulesInput [2]*Bases

type Bases []Base

type PairsInput []PairOfRulesInput

// StructOnlyPairInput is recursive, so its schema needs a type.
type StructOnlyPairInput struct {
	ByName map[string]StructOnlyPairInput `json:"byName" validate:"dive"`
	Pair   [2]struct {
		Flag *bool `json:"flag" validate:"required"`
	} `json:"pair" validate:"dive,structonly"`
}

// StructOnlyRingInput: structonly names a schema without the rules.
type StructOnlyRingInput struct {
	Next *StructOnlyRingInput `json:"next,omitempty" validate:"structonly"`
	Pair [2]int               `json:"pair"`
	Name string               `json:"name" validate:"max=3"`
}

type BytesOf[E any] struct {
	Payload []E `json:"payload"`
}

type TagOnly[P any] = struct {
	Payload any `json:"payload" tstype:"P"`
}

type BoxOf[E any] struct {
	Value E `json:"value"`
}

type BytesBehindTagInput struct {
	Direct TagOnly[BytesOf[byte]]        `json:"direct"`
	Boxed  BoxOf[TagOnly[BytesOf[byte]]] `json:"boxed"`
}

type KeyOf[K ~string] = struct {
	Of any `json:"of" tstype:"Record<K, number>"`
}

type EitherOf[K ~string | ~int] = struct {
	Of any `json:"of" tstype:"Record<K, number>"`
}

// SharedAliasInput: both aliases stand for one Go type.
type SharedAliasInput struct {
	Key    BoxOf[*KeyOf[Region]]    `json:"key"`
	Either BoxOf[*EitherOf[Region]] `json:"either"`
}

type Mid struct {
	Base `tstype:",extends"`
	M    string `json:"m"`
}

// PointerBaseInput: a nil *Mid leaves out the fields of Base as well.
type PointerBaseInput struct {
	*Mid
	N int `json:"n"`
}

type Inner struct {
	F string `json:"f" validate:"min=2"`
	G string `json:"g"`
}

// ShadowedRuleInput: JSON cannot set Inner.F, whose rule Go checks.
type ShadowedRuleInput struct {
	Inner
	F string `json:"f"`
}

type ComparedZeroInput struct {
	I int     `json:"i,omitempty" validate:"ne=2"`
	F float64 `json:"f,omitempty" validate:"ne=1.5"`
	E uint8   `json:"e,omitempty" validate:"eq=0|gt=5"`
}

type RawPointer *json.RawMessage

// DefinedPointerInput: a defined pointer hides the methods of what it points
// to from the original decoder.
type DefinedPointerInput struct {
	Raw RawPointer `json:"raw"`
}

type AliasOfBase = Base

type AliasOfAlias = AliasOfBase

type MapOfAlias = map[string]AliasOfBase

// AliasListInput and the inputs below are collections whose elements Go
// validates, as it does without the alias.
type AliasListInput []AliasOfBase

type AliasMapInput map[string]AliasOfBase

type AliasGridInput [][]AliasOfBase

type AliasPointersInput []*AliasOfBase

type AliasPairInput [2]AliasOfBase

type AliasChainInput []AliasOfAlias

type AliasMapsInput []MapOfAlias
