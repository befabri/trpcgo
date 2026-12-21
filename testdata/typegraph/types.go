package typegraph

type RecursiveMap map[string]RecursiveMap
type RecursiveSlice []RecursiveSlice

type MutualMap map[string]MutualSlice
type MutualSlice []MutualMap

type RecursiveInput struct {
	Map    RecursiveMap   `json:"map"`
	Slice  RecursiveSlice `json:"slice"`
	Mutual MutualMap      `json:"mutual"`
}

type Generic[T any] struct {
	Value  T           `json:"value" validate:"required"`
	Values []T         `json:"values" validate:"dive,required"`
	Next   *Generic[T] `json:"next,omitempty"`
}

type Collection[T any] []T

type GenericInput struct {
	Text   Generic[string]  `json:"text"`
	Wide   Generic[int16]   `json:"wide"`
	Number Generic[int8]    `json:"number"`
	Items  Collection[int8] `json:"items" validate:"dive,min=1"`
}

type GenericInlineNode[T any] struct {
	Value  T `json:"value"`
	Inline struct {
		Next *GenericInlineNode[T] `json:"next,omitempty"`
	} `json:"inline"`
	Children []struct {
		Next *GenericInlineNode[T] `json:"next,omitempty"`
	} `json:"children,omitempty"`
	ByName map[string]struct {
		Next *GenericInlineNode[T] `json:"next,omitempty"`
	} `json:"byName,omitempty"`
}

type GenericInlineRecursiveInput struct {
	Narrow GenericInlineNode[int8]  `json:"narrow"`
	Wide   GenericInlineNode[int16] `json:"wide"`
}

type DefinedNumber *int8
type NumberPointer = *int8

type QuotedPointerInput struct {
	Defined DefinedNumber  `json:"defined,string" validate:"omitnil,min=1"`
	Alias   NumberPointer  `json:"alias,string"`
	Nested  *DefinedNumber `json:"nested,string"`
}

type InlineInput struct {
	OptionalName string `json:"optionalName" validate:"omitempty,min=2"`
	Details      struct {
		Count  int8   `json:"count" validate:"min=1"`
		Name   string `json:"name" validate:"min=2"`
		Secret string `json:"secret" zod_omit:"true"`
		Low    int    `json:"low"`
		High   int    `json:"high" validate:"gtefield=Low"`
	} `json:"details"`
	Items []struct {
		Name string `json:"name" validate:"min=2"`
	} `json:"items" validate:"dive"`
	Map map[string]struct {
		Count int8 `json:"count" validate:"min=1"`
	} `json:"map" validate:"dive"`
	Next *InlineInput `json:"next,omitempty"`
}

type State string

const (
	StateReady State = "ready"
	StateDone  State = "done"
)

type Level int8

const (
	LevelLow  Level = 1
	LevelHigh Level = 2
)

type Fraction float32

const (
	FractionTenth Fraction = 0.1
	FractionHalf  Fraction = 0.5
)

type Ratio float64

const (
	RatioEighth Ratio = 0.125
	RatioOne    Ratio = 1
)

type Flag bool

const (
	FlagOn  Flag = true
	FlagOff Flag = false
)

// FlagInput places named constant types of two Go kinds where raw JSON
// decoding checks the wire kind before the schema runs.
type FlagInput struct {
	Flag  Flag  `json:"flag"`
	Level Level `json:"level"`
}

type EnumInput struct {
	State    State            `json:"state" validate:"required"`
	Sparse   map[State]int8   `json:"sparse"`
	Numeric  map[Level]string `json:"numeric"`
	Fraction Fraction         `json:"fraction,omitempty,string"`
	Ratio    Ratio            `json:"ratio,omitempty,string"`
}

type NarrowInput = Generic[int8]
type WideInput = Generic[int16]

type GenericBase[T any] struct {
	Value T `json:"value" validate:"min=1"`
}

type GenericDerived[T any] struct {
	GenericBase[T] `tstype:",extends"`
	Label          string `json:"label"`
}

type GenericExtendedInput struct {
	Narrow GenericDerived[int8]  `json:"narrow"`
	Wide   GenericDerived[int16] `json:"wide"`
}

// Both byte and int map to number, but their slices have different JSON
// types. The client writes Packet<number> for the int instance alone, and
// the byte instance from its concrete type.
type Packet[T any] struct {
	Payload []T        `json:"payload"`
	Check   [2]T       `json:"check"`
	Next    *Packet[T] `json:"next,omitempty"`
}

type PacketLink struct {
	Data Packet[byte] `json:"data"`
	Next *PacketLink  `json:"next,omitempty"`
}

type PacketRow struct {
	Data Packet[byte] `json:"data,omitempty" zod_omit:"true"`
	Next *PacketRow   `json:"next,omitempty"`
}

type PacketContainer[T any] struct {
	Data Packet[T] `json:"data,omitempty" zod_omit:"true"`
}

type OmittedPacketInput struct {
	Container PacketContainer[byte] `json:"container"`
	Data      Packet[byte]          `json:"data,omitempty" zod_omit:"true"`
	Numbers   Packet[int]           `json:"numbers,omitempty" zod_omit:"true"`
	Link      PacketLink            `json:"link,omitempty" zod_omit:"true"`
	Batch     [2]PacketLink         `json:"batch,omitempty" zod_omit:"true"`
	Rows      [2]PacketRow          `json:"rows" validate:"dive"`
	Checked   int                   `json:"checked" validate:"min=1"`
}

// The omitted types in OmittedInheritanceInput bind the parameter of
// Inherited to different types, including a type that embeds it.
type Inherited[T any] struct {
	Value T `json:"value"`
}

type InheritedConcrete struct {
	Inherited[int8] `tstype:",extends"`
	Label           string `json:"label"`
}

type InheritedRenamed[U any] struct {
	Inherited[U] `tstype:",extends"`
}

type InheritedSlice[T any] struct {
	Inherited[[]T] `tstype:",extends"`
}

type InheritedMap[T any] struct {
	Inherited[map[string]T] `tstype:",extends"`
}

type InheritedNested[T any] struct {
	InheritedSlice[map[string]T] `tstype:",extends"`
	Label                        T `json:"label"`
}

// An empty base imposes no restrictions on a derived type's own fields.
type InheritedEmpty[T any] struct{}

type InheritedPartial[T any] struct {
	*InheritedEmpty[T] `tstype:",extends"`
	*Inherited[T]      `tstype:",extends"`
	Label              string `json:"label"`
}

type InheritedKeyed[K comparable, V any] struct {
	ByKey map[K]V `json:"byKey"`
}

type InheritedBoth[T any] struct {
	InheritedEmpty[T]           `tstype:",extends"`
	Inherited[T]                `tstype:",extends"`
	InheritedKeyed[string, []T] `tstype:",extends"`
}

type InheritedSelf struct {
	Inherited[*InheritedSelf] `tstype:",extends"`
}

type InheritedText = Inherited[string]
type InheritedCount = Inherited[int8]

// Both embedded types supply value at the same depth, so encoding/json
// drops it.
type InheritedAmbiguous struct {
	InheritedText  `tstype:",extends"`
	InheritedCount `tstype:",extends"`
	Label          string `json:"label"`
}

type OmittedInheritanceInput struct {
	Concrete  InheritedConcrete      `json:"concrete,omitempty" zod_omit:"true"`
	Renamed   InheritedRenamed[bool] `json:"renamed,omitempty" zod_omit:"true"`
	Slice     InheritedSlice[string] `json:"slice,omitempty" zod_omit:"true"`
	Map       InheritedMap[int8]     `json:"map,omitempty" zod_omit:"true"`
	Nested    InheritedNested[bool]  `json:"nested,omitempty" zod_omit:"true"`
	Partial   InheritedPartial[bool] `json:"partial,omitempty" zod_omit:"true"`
	Both      InheritedBoth[int8]    `json:"both,omitempty" zod_omit:"true"`
	Self      InheritedSelf          `json:"self,omitempty" zod_omit:"true"`
	Ambiguous InheritedAmbiguous     `json:"ambiguous,omitempty" zod_omit:"true"`
	Checked   int8                   `json:"checked" validate:"min=1"`
}

type DiagnosticInput struct {
	Invalid    int              `json:"invalid" validate:"email"`
	ValidMap   map[string]int   `json:"validMap" validate:"dive,keys,email,endkeys,min=1"`
	NestedMaps []map[string]int `json:"nestedMaps" validate:"dive,dive,keys,email,endkeys,min=1"`
}

type RequiredOmitInput struct {
	Text    string         `json:"text,omitempty" validate:"omitempty,min=2" tstype:",required"`
	Pointer *string        `json:"pointer,omitempty" validate:"omitempty,email" tstype:",required"`
	Map     map[string]int `json:"map,omitempty" validate:"omitempty,dive,min=1" tstype:",required"`
	Details struct {
		Value string `json:"value,omitempty" validate:"omitempty,min=2" tstype:",required"`
	} `json:"details"`
	Next *RequiredOmitInput `json:"next,omitempty" validate:"omitempty"`
}

type RecursiveIntegerMap map[int8]RecursiveIntegerMap

type IntegerMapInput struct {
	Values    map[int8]int8          `json:"values"`
	Nested    map[int8]map[int8]int8 `json:"nested"`
	Recursive RecursiveIntegerMap    `json:"recursive"`
	Next      *IntegerMapInput       `json:"next,omitempty"`
}

type Replacement string

const (
	ReplacementRune Replacement = "�"
	ReplacementOK   Replacement = "ok"
)

type FloatChoice float64

const (
	FloatOne FloatChoice = 1
	FloatTwo FloatChoice = 2
)

type NarrowChoice float32

const (
	NarrowTenth NarrowChoice = 0.1
	NarrowNext  NarrowChoice = 1.0000001192092896
)

// DecodedEnumInput places named constants in plain, quoted, and map-key
// positions so decoded values are checked against the underlying scalar.
type DecodedEnumInput struct {
	Value    Replacement          `json:"value"`
	Quoted   Replacement          `json:"quoted,string"`
	Float    FloatChoice          `json:"float,string"`
	Narrow   NarrowChoice         `json:"narrow,string"`
	Sparse   map[Replacement]int8 `json:"sparse"`
	Optional *FloatChoice         `json:"optional,omitempty,string" validate:"omitnil,gt=0"`
}

// Cycles through anonymous structs pass no struct definition, so only the
// named type in the cycle can stop the mappers.
type AnonymousMenu []struct {
	Label    string        `json:"label" validate:"required"`
	Children AnonymousMenu `json:"children" validate:"dive"`
}

type AnonymousTree map[string]struct {
	Size int8          `json:"size" validate:"min=1"`
	Kids AnonymousTree `json:"kids"`
}

type AnonymousChain []*struct {
	Next AnonymousChain `json:"next,omitempty"`
}

type AnonymousList[T any] []struct {
	Value T                `json:"value"`
	Next  AnonymousList[T] `json:"next"`
}

// AnonymousLink is a defined pointer. Those are written out where they are
// used, except one that leads back to itself.
type AnonymousLink *struct {
	Next AnonymousLink `json:"next,omitempty"`
}

type AnonymousRecursionInput struct {
	Menu  AnonymousMenu       `json:"menu"`
	Tree  AnonymousTree       `json:"tree"`
	Chain AnonymousChain      `json:"chain"`
	List  AnonymousList[int8] `json:"list"`
	Link  AnonymousLink       `json:"link,omitempty"`
}

// Named scalars stay open, with or without constants, but oneof narrows a
// field of such a type to its values.
type OneofRole string

const (
	OneofRoleAdmin  OneofRole = "admin"
	OneofRoleEditor OneofRole = "editor"
)

type OneofLevel int8

const (
	OneofLevelLow  OneofLevel = 1
	OneofLevelHigh OneofLevel = 2
)

type OneofCode string

type OneofNamedInput struct {
	Role     OneofRole  `json:"role" validate:"oneof=admin editor"`
	Optional OneofRole  `json:"optional,omitempty" validate:"omitempty,oneof=admin editor"`
	Level    OneofLevel `json:"level" validate:"oneof=1 2"`
	Code     OneofCode  `json:"code" validate:"oneof=x y"`
	Open     OneofRole  `json:"open"`
}

// Generic map declarations keep the key constraint TypeScript needs, so every
// instantiation type-checks against the generic declaration.
type StringKeyed[K ~string, V any] map[K]V
type NumberKeyed[K ~int8 | ~int16, V any] map[K]V
type ComparableKeyed[K comparable, V any] map[K]V
type ComparableList[T comparable] []T

type Region string

type GenericMapInput struct {
	Names   StringKeyed[string, int8]     `json:"names"`
	Regions StringKeyed[Region, bool]     `json:"regions"`
	Counts  NumberKeyed[int8, string]     `json:"counts"`
	Lookup  ComparableKeyed[string, int8] `json:"lookup"`
	Ids     ComparableKeyed[int8, string] `json:"ids"`
	Listed  ComparableList[Region]        `json:"listed"`
}

// Items and First refer to Page's argument. Pick, ByKey and Element
// declare a T of their own.
type Page[T any] struct {
	Items   []T    `json:"items,omitempty" tstype:"ReadonlyArray<T>" zod_omit:"true"`
	First   *T     `json:"first,omitempty" tstype:"{ T: T } | null" zod_omit:"true"`
	Pick    string `json:"pick,omitempty" tstype:"<T>(item: T) => T" zod_omit:"true"`
	ByKey   string `json:"byKey,omitempty" tstype:"{ [T in 'a' | 'b']?: T }" zod_omit:"true"`
	Element string `json:"element,omitempty" tstype:"string[] extends Array<infer T> ? T : never" zod_omit:"true"`
	Total   int    `json:"total"`
}

type PageInput struct {
	Regions Page[Region] `json:"regions"`
}

// A tag names the parameter of the declaration that wrote it. The three
// structs below hold one Go type, a Scoped of the same struct literal, and
// the tag of each literal is in a scope of its own: the parameter of
// ScopedItems, the parameter of ScopedCounts, and the package type Scope.
type Scope struct {
	ID int `json:"id"`
}

type ScopeItem struct {
	Name string `json:"name"`
}

type Scoped[V any] struct {
	Value V `json:"value"`
}

type ScopedItems[Scope any] struct {
	Held Scoped[struct {
		Tagged any `json:"tagged,omitempty" tstype:"Scope" zod_omit:"true"`
	}] `json:"held"`
}

type ScopedCounts[Scope any] struct {
	Held Scoped[struct {
		Tagged any `json:"tagged,omitempty" tstype:"Scope" zod_omit:"true"`
	}] `json:"held"`
}

type ScopedPlain struct {
	Held Scoped[struct {
		Tagged any `json:"tagged,omitempty" tstype:"Scope" zod_omit:"true"`
	}] `json:"held"`
}

// ScopedPointer is a generic defined pointer. Its tag is bound as one
// behind a generic alias is.
type ScopedPointer[Scope any] *struct {
	Items  []Scope `json:"items"`
	Tagged any     `json:"tagged,omitempty" tstype:"Array<Scope>" zod_omit:"true"`
}

// ScopedHolder writes its argument in a tag and in a field. Both have the
// type Go's JSON has for the argument.
type ScopedHolder[Scope any] struct {
	Tagged any   `json:"tagged,omitempty" tstype:"ReadonlyArray<Scope>" zod_omit:"true"`
	Value  Scope `json:"value"`
}

// TagLoop refers to itself with a struct whose tag names its parameter.
type TagLoop[T any] struct {
	Value T `json:"value"`
	Next  *TagLoop[struct {
		Tagged any `json:"tagged,omitempty" tstype:"T" zod_omit:"true"`
	}] `json:"next"`
}

// TagBoxLoop does so with another generic type in between.
type TagBoxLoop[T any] struct {
	Value T `json:"value"`
	Next  *TagBoxLoop[Scoped[struct {
		Tagged any `json:"tagged,omitempty" tstype:"T[]"`
	}]] `json:"next"`
}

// TagTwice passes such a struct through a second generic type.
type TagTwice[T any] struct {
	Held TagHolder[struct {
		Tagged any `json:"tagged,omitempty" tstype:"T" zod_omit:"true"`
	}] `json:"held"`
}

type TagHolder[V any] struct {
	Held Scoped[V] `json:"held"`
}

// TagRows holds an instance whose client type is written from the Go type, in
// a fixed array and beside one.
type TagRows[T any] struct {
	Rows [2]Scoped[*struct {
		Tagged any   `json:"tagged,omitempty" tstype:"T" zod_omit:"true"`
		Items  []int `json:"items"`
	}] `json:"rows"`
	Row Scoped[*struct {
		Tagged any   `json:"tagged,omitempty" tstype:"T" zod_omit:"true"`
		Items  []int `json:"items"`
	}] `json:"row"`
}

type NestedTagInput struct {
	Loop  TagLoop[ScopeItem]    `json:"loop"`
	Boxed TagBoxLoop[ScopeItem] `json:"boxed"`
	Twice TagTwice[ScopeItem]   `json:"twice"`
	Rows  TagRows[ScopeItem]    `json:"rows"`
}

// ScopedInput reaches the same instance of ScopedItems through a promoted
// field and through Other.
type ScopedInput struct {
	ScopedItems[struct {
		Note any `json:"note" tstype:"string"`
	}]
	Other ScopedItems[struct {
		Note any `json:"note" tstype:"string"`
	}] `json:"other"`
	Items   ScopedItems[ScopeItem]     `json:"items"`
	Counts  ScopedCounts[int]          `json:"counts"`
	Plain   ScopedPlain                `json:"plain"`
	Scope   Scope                      `json:"scope"`
	Pointer ScopedPointer[ScopeItem]   `json:"pointer"`
	Bytes   ScopedHolder[Packet[byte]] `json:"bytes"`
	Padded  ScopedHolder[[2]*int]      `json:"padded"`
	Text    ScopedHolder[[]byte]       `json:"text"`
}
