package validationcontract

import "encoding/json"

type ContainerMapBounds struct {
	Values map[string]int `json:"values" validate:"min=1,max=2"`
}

type ContainerArrayBounds struct {
	Values []int `json:"values" validate:"gt=1,lte=3"`
}

type ContainerRequired struct {
	Values map[string]string `json:"values" validate:"required"`
	List   []string          `json:"list" validate:"required"`
}

type ContainerOptionalMap struct {
	Values map[string]string `json:"values,omitempty" validate:"omitempty,min=1,dive,required"`
}

type ContainerNestedKeys struct {
	Values map[string][]string `json:"values" validate:"dive,keys,startswith=team_,endkeys,min=1,dive,required,email"`
}

type ContainerIntegerKeys struct {
	Values map[int8]int `json:"values" validate:"dive,keys,min=-2,max=2,endkeys,gt=0"`
}

type ContainerKey string

// oneof on the keys names the keys a map may hold. It never has to hold them
// all, or any.
type ContainerChosenKeys struct {
	Values map[string]int       `json:"values" validate:"dive,keys,oneof=low high,endkeys,gt=0"`
	Single map[string]int       `json:"single" validate:"dive,keys,oneof=only,endkeys"`
	Named  map[ContainerKey]int `json:"named" validate:"dive,keys,oneof=low high,endkeys"`
}

// encoding/json replaces an unpaired surrogate escape with U+FFFD in keys as
// well as values, so such keys name one map entry.
type MapSurrogateKeys struct {
	Values map[string]int `json:"values" validate:"len=1"`
}

type ContainerNamedMap map[string]int

type ContainerNamedValues struct {
	Values ContainerNamedMap `json:"values" validate:"min=1,dive,keys,startswith=key_,endkeys,gt=0"`
}

type ContainerBytes struct {
	Value []byte `json:"value" validate:"min=2,max=3,dive,gte=1"`
}

// required accepts any decoded []byte, since encoding/json never leaves a JSON
// string nil, and the size rules count the decoded bytes.
type ContainerBytesRequired struct {
	Value []byte `json:"value" validate:"required"`
}

type ContainerBytesUpperBound struct {
	Value []byte `json:"value" validate:"max=1"`
}

type ContainerBytesStrictBounds struct {
	Value []byte `json:"value" validate:"gt=0,lt=2"`
}

type ContainerForest []ContainerForest
type ContainerForestAlias = ContainerForest

type ContainerForestBare struct {
	Values ContainerForest `json:"values" validate:"dive,dive,dive"`
}

type ContainerForestBound struct {
	Values ContainerForestAlias `json:"values" validate:"dive,dive,dive,min=1"`
}

// ContainerIndex and ContainerLevels reach themselves through a collection
// without a name.
type ContainerIndex map[string][]ContainerIndex

type ContainerIndexBound struct {
	Values ContainerIndex `json:"values" validate:"dive,dive,dive,min=1"`
}

type ContainerLevels []map[string]ContainerLevels

type ContainerLevelsBound struct {
	Values ContainerLevels `json:"values" validate:"dive,dive,dive,min=1"`
}

type ContainerTree map[string]ContainerSubtree
type ContainerSubtree = ContainerTree

type ContainerTreeBound struct {
	Values ContainerTree `json:"values" validate:"dive,keys,min=2,endkeys,dive,keys,min=3,endkeys,min=1"`
}

type ContainerBranches []*ContainerLeaves
type ContainerLeaves map[string]ContainerBranches

type ContainerMutualBound struct {
	Values ContainerBranches `json:"values" validate:"dive,dive,dive,dive,keys,startswith=inner,endkeys,min=1"`
}

type ContainerRing [2][]ContainerRing

type ContainerRingBound struct {
	Values ContainerRing `json:"values" validate:"dive,dive,dive,min=1"`
}

type UniquePoint struct {
	Label string  `json:"label,omitempty"`
	Count float32 `json:"count,omitempty"`
}

type UniqueStructs struct {
	Values []UniquePoint `json:"values" validate:"unique,dive"`
}

type UniqueArrays struct {
	Values [][2]int8 `json:"values" validate:"unique"`
}

type UniqueRecords struct {
	Values []UniqueRecord `json:"values" validate:"unique=ID,dive"`
}

type UniqueRecord struct {
	ID      int8     `json:"wireID,omitempty"`
	Payload []string `json:"payload"`
}

type UniquePointerRecords struct {
	Values []UniquePointerRecord `json:"values" validate:"unique=ID,dive"`
}

type UniquePointerRecord struct {
	ID    *int8  `json:"id,omitempty"`
	Label string `json:"label"`
}

type UniqueQuotedRecords struct {
	Values []UniqueQuotedRecord `json:"values" validate:"unique=ID,dive"`
}

type UniqueQuotedRecord struct {
	ID    int64  `json:"id,string"`
	Label string `json:"label"`
}

// validator keys uniqueness of a json.Number by its text, which a quoted
// Number preserves exactly.
type UniqueNumberRecords struct {
	Values []UniqueNumberRecord `json:"values" validate:"unique=Amount,dive"`
}

type UniqueNumberRecord struct {
	Amount json.Number `json:"amount,string"`
	Label  string      `json:"label"`
}

type UniqueFloatRecords struct {
	Values []UniqueFloatRecord `json:"values" validate:"unique=ID,dive"`
}

type UniqueFloatRecord struct {
	ID    float32 `json:"id,string"`
	Label string  `json:"label"`
}

type UniqueMapStructs struct {
	Values map[string]UniquePoint `json:"values" validate:"unique=Ignored"`
}

type UniqueEmbeddedID struct {
	ID string `json:"identifier"`
}

type UniqueEmbeddedRecord struct {
	UniqueEmbeddedID
	Label string `json:"label"`
}

type UniqueEmbeddedRecords struct {
	Values []UniqueEmbeddedRecord `json:"values" validate:"unique=ID,dive"`
}

type UniqueSelectedArrays struct {
	Values []UniqueSelectedArray `json:"values" validate:"unique=Pair,dive"`
}

type UniqueSelectedArray struct {
	Pair  [2]int8 `json:"pair,omitempty"`
	Label string  `json:"label"`
}

type UniqueStructPointers struct {
	Values []*UniquePoint `json:"values" validate:"unique,dive"`
}

type UniqueNestedValues struct {
	Values [][]UniquePoint `json:"values" validate:"dive,unique,dive"`
}

type UniqueShadowedID struct {
	ID int8 `json:"innerID"`
}

type UniqueShadowedRecord struct {
	UniqueShadowedID
	ID int8 `json:"outerID"`
}

type UniqueShadowedRecords struct {
	Values []UniqueShadowedRecord `json:"values" validate:"unique=ID,dive"`
}

type MapMinimum struct {
	Values map[int]int `json:"values" validate:"min=2"`
}

type MapUnique struct {
	Values map[int]int `json:"values" validate:"unique"`
}

type MapDive struct {
	Values map[int]int `json:"values" validate:"dive,min=1"`
}

type MapRoundtrip struct {
	Values map[int]int `json:"values"`
}

type MapNarrow struct {
	Values map[int8]int8 `json:"values" validate:"dive,min=1"`
}

type MapStructValue struct {
	Count int8 `json:"count" validate:"min=1"`
}

type MapStruct struct {
	Values map[int]MapStructValue `json:"values" validate:"dive"`
}

type MapNested struct {
	Values map[int]map[int]int `json:"values" validate:"dive,min=2,dive,min=1"`
}

type MapKeyRules struct {
	Values map[int]int `json:"values" validate:"dive,keys,min=1,max=2,endkeys,min=1"`
}

// Root collections are whole procedure inputs. StructValidator validates every
// struct their elements reach, whereas a field without dive never enters them.
type RootItem struct {
	Name string `json:"name" validate:"required"`
}

type RootItems []RootItem

type RootItemPointers []*RootItem

type RootItemMap map[string]RootItem

type RootItemArray [2]RootItem

type RootItemGroups map[string][]RootItem

type RootItemBatches []RootItems

type RootItemsField struct {
	Items RootItems `json:"items"`
}

type RootItemsDive struct {
	Items RootItems `json:"items" validate:"dive"`
}

// A cycle through an anonymous struct: the root enters its elements and dive
// re-enters each nested menu, while a struct field without dive does not.
type RootMenu []struct {
	Label    string   `json:"label" validate:"required"`
	Children RootMenu `json:"children" validate:"dive"`
}

type RootMenuField struct {
	Menu RootMenu `json:"menu"`
}

// The dive rules below sit on a field of the collection's own element, so
// they apply again at every depth. A rule after dive adds to what the
// collection's own schema validates: each element, each key, or the inner
// slice a single dive stops at.
type RecursiveNodes []struct {
	ID   int            `json:"id" validate:"min=1"`
	Kids RecursiveNodes `json:"kids" validate:"dive,required"`
}

type RecursiveNodesInput struct {
	Values RecursiveNodes `json:"values" validate:"dive"`
}

type RecursiveMenu []*struct {
	Label    string        `json:"label" validate:"required"`
	Children RecursiveMenu `json:"children" validate:"max=2,dive,required"`
}

// RecursiveMenuMaps and RecursiveMenuRows hold the struct that leads back to
// them behind a collection without a name.
type RecursiveMenuMaps []map[string]*struct {
	Label    string            `json:"label" validate:"required"`
	Children RecursiveMenuMaps `json:"children" validate:"max=2,dive,dive,required"`
}

type RecursiveMenuMapsInput struct {
	Values RecursiveMenuMaps `json:"values" validate:"dive,dive"`
}

type RecursiveMenuRows [][]*struct {
	Label    string            `json:"label" validate:"required"`
	Children RecursiveMenuRows `json:"children" validate:"max=2,dive,dive,required"`
}

type RecursiveMenuRowsInput struct {
	Values RecursiveMenuRows `json:"values" validate:"dive,dive"`
}

type RecursiveMenuInput struct {
	Values RecursiveMenu `json:"values" validate:"dive"`
}

type RecursiveMenuField struct {
	Values RecursiveMenu `json:"values"`
}

type RecursiveList[T any] []struct {
	Value T                `json:"value" validate:"min=1"`
	Next  RecursiveList[T] `json:"next" validate:"dive,required"`
}

type RecursiveListInput struct {
	Values RecursiveList[int8] `json:"values" validate:"dive"`
}

type RecursiveGroups map[string]struct {
	Sub RecursiveGroups `json:"sub" validate:"dive,keys,min=2,endkeys"`
}

type RecursiveGroupsInput struct {
	Values RecursiveGroups `json:"values" validate:"dive"`
}

type RecursiveChain []*struct {
	Value int            `json:"value" validate:"min=1"`
	Next  RecursiveChain `json:"next" validate:"dive,omitnil"`
}

type RecursiveChainInput struct {
	Values RecursiveChain `json:"values" validate:"dive"`
}

// One dive stops at the inner slice: validator does not enter its structs.
type RecursiveGrid [][]struct {
	Value int           `json:"value" validate:"min=1"`
	Kids  RecursiveGrid `json:"kids" validate:"dive,min=1"`
}

type RecursiveGridInput struct {
	Values RecursiveGrid `json:"values" validate:"dive,dive"`
}

type RecursiveGridDeep [][]struct {
	Value int               `json:"value" validate:"min=1"`
	Kids  RecursiveGridDeep `json:"kids" validate:"dive,min=1,dive"`
}

type RecursiveGridDeepInput struct {
	Values RecursiveGridDeep `json:"values" validate:"dive,dive"`
}

type RecursiveOuter []struct {
	Inner RecursiveInner `json:"inner" validate:"dive"`
}

type RecursiveInner []struct {
	Label string         `json:"label" validate:"required"`
	Outer RecursiveOuter `json:"outer" validate:"min=1,dive,required"`
}

type RecursiveOuterInput struct {
	Values RecursiveOuter `json:"values" validate:"dive"`
}

// The element is a named struct, whose schema refers to itself through the
// dive on its own field.
type RecursiveEntries []*RecursiveEntry

type RecursiveEntry struct {
	Label    string           `json:"label" validate:"required"`
	Children RecursiveEntries `json:"children" validate:"max=2,dive,required"`
}

type RecursiveEntriesInput struct {
	Values RecursiveEntries `json:"values" validate:"dive"`
}

// ContainerSections reaches itself through an alias of a collection.
type ContainerSection = map[string]*struct {
	Title    string            `json:"title" validate:"required"`
	Sections ContainerSections `json:"sections" validate:"max=2,dive,required"`
}

type ContainerSections []ContainerSection

type ContainerSectionsInput struct {
	Sections ContainerSections `json:"sections" validate:"dive,dive"`
}

// ContainerLinks reaches itself through a defined pointer.
type ContainerLinks []struct {
	Name string        `json:"name" validate:"required"`
	Next ContainerLink `json:"next"`
}

type ContainerLink *struct {
	Links ContainerLinks `json:"links" validate:"dive"`
}

type ContainerLinkAlias = []struct {
	Name string                `json:"name" validate:"required"`
	Next ContainerAliasPointer `json:"next"`
}

type ContainerAliasPointer *struct {
	Links ContainerLinkAlias `json:"links" validate:"dive"`
}

// The pointers below lead back to themselves through no other declared type.
type ContainerItem = struct {
	Name string           `json:"name" validate:"required"`
	Next ContainerItemRef `json:"next"`
}

type ContainerItemRef *struct {
	Item ContainerItem `json:"item"`
}

type ContainerPointerMap *map[string]struct {
	Name string              `json:"name" validate:"required"`
	Kids ContainerPointerMap `json:"kids" validate:"omitempty,dive"`
}

type ContainerPointerRows *[]struct {
	Name string               `json:"name" validate:"required"`
	Kids ContainerPointerRows `json:"kids" validate:"omitempty,max=2,dive"`
}

type ContainerLinksInput struct {
	Item  ContainerLink         `json:"item,omitempty"`
	Alias ContainerAliasPointer `json:"alias,omitempty"`
	Ref   ContainerItemRef      `json:"ref,omitempty"`
	Map   ContainerPointerMap   `json:"map,omitempty" validate:"omitempty,dive"`
	Rows  ContainerPointerRows  `json:"rows,omitempty" validate:"omitempty,dive"`
}

// The collections below are whole inputs, whose every element is validated.
// Their elements lead back to themselves.
type ContainerPointerNode *struct {
	Name string                 `json:"name" validate:"required"`
	Kids []ContainerPointerNode `json:"kids" validate:"dive"`
}

type (
	ContainerPointerForest []ContainerPointerNode
	ContainerPointerIndex  map[string][]ContainerPointerNode
	ContainerPointerPair   [2]ContainerPointerNode
)

type ContainerRootLoop []ContainerRootStep

type ContainerRootStep *[]struct {
	Name string            `json:"name" validate:"required"`
	Back ContainerRootLoop `json:"back"`
}

type ContainerRootOuter []ContainerRootInner

type ContainerRootInner []struct {
	Name string             `json:"name" validate:"required"`
	Back ContainerRootOuter `json:"back" validate:"dive,dive"`
}

// ContainerEmbedNode leads back to itself through the fields of a struct it
// embeds.
type ContainerEmbedBase struct {
	Kids []ContainerEmbedNode `json:"kids" validate:"dive"`
}

type ContainerEmbedNode *struct {
	ContainerEmbedBase
	Name string `json:"name" validate:"required"`
}

type ContainerEmbedInput struct {
	Root ContainerEmbedNode `json:"root" validate:"required"`
}
