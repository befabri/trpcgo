package trpcgo

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"

	"github.com/befabri/trpcgo/internal/gojson"
)

// tRPC clients add fields to procedure input that the Go input struct may not
// declare. Strict input drops these reserved keys instead of rejecting the
// call, so a paginated query or a reconnecting subscription keeps working
// without the handler declaring a field it does not use.
const (
	reservedKeyCursor      = "cursor"
	reservedKeyDirection   = "direction"
	reservedKeyLastEventID = "lastEventId"
)

// reservedInputKeys returns the protocol keys a client may add to the input
// of a procedure of type typ that inputType does not declare. The keys are
// removed from the raw input before strict decoding. An input that decodes
// itself declares nothing and keeps them.
//
// The TanStack React Query integration sends direction with every page of an
// infinite query, which tRPC offers for queries whose input has a cursor. The
// SSE handler merges the Last-Event-Id of a reconnecting subscription into its
// input as lastEventId.
func reservedInputKeys(typ ProcedureType, inputType reflect.Type) []string {
	st := structType(inputType)
	if st == nil || inputDecodesByMethod(inputType) {
		return nil
	}
	var keys []string
	switch typ {
	case ProcedureQuery:
		if structDeclaresJSONKey(st, reservedKeyCursor) && !structDeclaresJSONKey(st, reservedKeyDirection) {
			keys = append(keys, reservedKeyDirection)
		}
	case ProcedureSubscription:
		if !structDeclaresJSONKey(st, reservedKeyLastEventID) {
			keys = append(keys, reservedKeyLastEventID)
		}
	}
	return keys
}

// reservedKeyFieldError returns an error naming the input field that a
// protocol key tRPC clients add selects only by folding case, or nil. Strict
// input rejects such a key, so every infinite query page or reconnect that
// sends it would fail.
func reservedKeyFieldError(path string, typ ProcedureType, inputType reflect.Type) error {
	st := structType(inputType)
	if st == nil || inputDecodesByMethod(inputType) {
		return nil
	}
	var key string
	switch typ {
	case ProcedureQuery:
		// tRPC offers an infinite query only for an input type whose cursor
		// key is spelled cursor.
		if _, exact, _ := jsonKeyField(st, reservedKeyCursor); !exact {
			return nil
		}
		key = reservedKeyDirection
	case ProcedureSubscription:
		key = reservedKeyLastEventID
	default:
		return nil
	}
	field, exact, ok := jsonKeyField(st, key)
	if !ok || exact {
		return nil
	}
	name := st.FieldByIndex(field.Index).Name
	return fmt.Errorf("%s %q: input field %s receives the %q key only by case, which strict input rejects; tag it json:%q", typ, path, name, key, key)
}

// inputDecodesByMethod reports whether encoding/json hands an input of type
// t, which the router decodes through a pointer it allocates, to a method of
// the type. The method reads the input's keys itself, so the fields of the
// type say nothing about them, and it gets the input with every key.
func inputDecodesByMethod(t reflect.Type) bool {
	if t == nil {
		return false
	}
	seen := make(map[reflect.Type]bool)
	for t, pointed := reflect.PointerTo(t), false; !seen[t]; t, pointed = t.Elem(), true {
		if gojson.DecodesByMethod(t, pointed) {
			return true
		}
		if t.Kind() != reflect.Pointer {
			break
		}
		seen[t] = true
	}
	return false
}

// structType returns the struct type behind t, following pointers, or nil.
func structType(t reflect.Type) reflect.Type {
	seen := make(map[reflect.Type]bool)
	for t != nil && t.Kind() == reflect.Pointer {
		if seen[t] {
			return nil // a pointer type that reaches itself, such as type P *P
		}
		seen[t] = true
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil
	}
	return t
}

// structDeclaresJSONKey reports whether encoding/json binds key to a field of
// st. Matching folds case, as the decoder does: a reserved key that selects a
// field only by case is not dropped, so strict input rejects it.
func structDeclaresJSONKey(st reflect.Type, key string) bool {
	_, _, ok := jsonKeyField(st, key)
	return ok
}

// jsonKeyField returns the field of st that encoding/json binds key to, and
// whether key is that field's exact name rather than one it matches by
// folding case.
func jsonKeyField(st reflect.Type, key string) (field gojson.Field, exact, ok bool) {
	fields := gojson.StructFields(st).List
	for _, f := range fields {
		if f.Name == key {
			return f, true, true
		}
	}
	folded := gojson.FoldName(key)
	for _, f := range fields {
		if !f.ExactName && gojson.FoldName(f.Name) == folded {
			return f, false, true
		}
	}
	return gojson.Field{}, false, false
}

// stripTopLevelKeys returns raw without the top-level object members named in
// keys. Remaining members keep their order, their duplicates and their exact
// value bytes, and any bytes after the object are copied through so the strict
// decoder still rejects trailing tokens. raw is returned unchanged when it is
// not a well-formed JSON object. Every copy of a repeated reserved key goes,
// so strict input checks keys on raw, not on the result.
func stripTopLevelKeys(raw json.RawMessage, keys []string) json.RawMessage {
	members, rest, ok := gojson.ObjectMembers(raw)
	if !ok {
		return raw
	}
	var out bytes.Buffer
	out.WriteByte('{')
	for _, m := range members {
		if slices.Contains(keys, m.Name) {
			continue
		}
		if out.Len() > 1 {
			out.WriteByte(',')
		}
		name, _ := json.Marshal(m.Name)
		out.Write(name)
		out.WriteByte(':')
		out.Write(m.Value)
	}
	out.WriteByte('}')
	out.Write(rest)
	return out.Bytes()
}
