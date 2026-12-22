package conformance

import "github.com/befabri/trpcgo/internal/gojson"

// known are the declared types that the generated files get wrong today, with
// the number of the issue in known-issues.md. A type that starts to pass
// fails the test until it is removed here, so the list stays true.
var known = map[string]int{
	"UUIDInput": 24, "UUIDsInput": 24, "UUIDRulesInput": 24, "NullUUIDInput": 24, "DecimalInput": 24,
	"NullInput": 24, "BigIntInput": 24, "AddrInput": 24, "IPInput": 24, "URLInput": 24, "LevelInput": 24,
	"ColorInput": 24, "MoneyInput": 24, "EitherInput": 24, "EmbedsTimeInput": 24, "EmbedsMoneyInput": 24,
	"EmbedsColorInput": 24, "NamesMoneyInput": 24,
	"UUIDKeysInput": 2, "AddrKeysInput": 2, "TimeInput": 2, "LevelKeysInput": 2,
	"RequiredAnyInput":     3,
	"ProtoKeysInput":       5,
	"EmailNumberInput":     7,
	"HiddenPointerInput":   8,
	"StampSetInput":        9,
	"RecordParameterInput": 11, "ShadowingParameterInput": 11, "PromotedParameterInput": 11,
	"UintptrKeysInput":   12,
	"NamedInstanceInput": 15,
	"NilElementsInput":   22, "NilNodesInput": 22,
	"DurationInput": 27, "BigIntegersInput": 27,
	"OmittedStructInput": 31,
	"PairOfRulesInput":   32, "PairsInput": 32,
	"StructOnlyRingInput": 33,
	"BytesBehindTagInput": 34,
	"SharedAliasInput":    35,
	"PointerBaseInput":    37,
	"ShadowedRuleInput":   38,
	"ComparedZeroInput":   39,
	"MissingStructInput":  40,
	"AliasListInput":      42, "AliasMapInput": 42,
}

func init() {
	// The two decoders of encoding/json disagree about these.
	if gojson.EmbedOption {
		known["JSONEmbedInput"] = 4
	}
	if !gojson.MethodsByType {
		known["DefinedPointerInput"] = 41
	}
	if gojson.LenientQuotedNumber {
		known["QuotedNumberInput"] = 6
	}
}
