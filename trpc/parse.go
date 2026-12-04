package trpc

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/befabri/trpcgo"
	"github.com/befabri/trpcgo/internal/gojson"
)

// parsedRequest represents a single procedure call extracted from an HTTP request.
type parsedRequest struct {
	path  string
	input json.RawMessage
	// proc is the procedure path named when the request arrived, or nil when
	// it named none. Every check on the call and the call itself use it, so
	// a registration during the request cannot change what the call is
	// between two of them.
	proc *trpcgo.ProcedureEntry
}

// procedureType returns the type of the procedure the call names, or "" when
// it names none.
func (c parsedRequest) procedureType() trpcgo.ProcedureType {
	if c.proc == nil {
		return ""
	}
	return c.proc.Type()
}

// isSubscription reports whether the call names a subscription.
func (c parsedRequest) isSubscription() bool {
	return c.procedureType() == trpcgo.ProcedureSubscription
}

// containsTraversal reports whether path has a "." or ".." segment.
func containsTraversal(path string) bool {
	for segment := range strings.SplitSeq(path, "/") {
		if segment == "." || segment == ".." {
			return true
		}
	}
	return false
}

// parseRequest extracts procedure path(s) and input(s) from an HTTP request.
// Strict input rejects a batch that repeats a call index.
func parseRequest(r *http.Request, basePath string, isBatch bool, maxBodySize int64, strict bool) ([]parsedRequest, error) {
	rawPath, ok := stripBasePath(r.URL.Path, basePath)
	if !ok || rawPath == "" {
		return nil, trpcgo.NewError(trpcgo.CodeNotFound, "no procedure path specified")
	}

	if !isBatch {
		if containsTraversal(rawPath) {
			return nil, trpcgo.NewError(trpcgo.CodeBadRequest, "invalid procedure path")
		}
		input, err := parseInput(r, maxBodySize)
		if err != nil {
			return nil, err
		}
		return []parsedRequest{{path: rawPath, input: input}}, nil
	}

	// Batch: paths are comma-separated.
	paths := strings.Split(rawPath, ",")
	if slices.ContainsFunc(paths, containsTraversal) {
		return nil, trpcgo.NewError(trpcgo.CodeBadRequest, "invalid procedure path")
	}
	var rawInputs []byte
	if r.Method == http.MethodGet {
		rawInput := r.URL.Query().Get("input")
		if maxBodySize > 0 && int64(len(rawInput)) > maxBodySize {
			return nil, trpcgo.NewError(trpcgo.CodePayloadTooLarge, "query input too large")
		}
		rawInputs = []byte(rawInput)
	} else {
		body, err := readBody(r, maxBodySize)
		if err != nil {
			return nil, err
		}
		rawInputs = body
	}
	var indexedInputs map[string]json.RawMessage
	if len(rawInputs) > 0 {
		inputs, err := batchInputs(rawInputs, len(paths), strict)
		if err != nil {
			return nil, err
		}
		indexedInputs = inputs
	}

	results := make([]parsedRequest, len(paths))
	for i, path := range paths {
		results[i] = parsedRequest{
			path:  path,
			input: indexedInputs[fmt.Sprintf("%d", i)],
		}
	}
	return results, nil
}

// parseInput extracts the input for a single (non-batch) procedure call.
func parseInput(r *http.Request, maxBodySize int64) (json.RawMessage, error) {
	if r.Method == http.MethodGet {
		rawInput := r.URL.Query().Get("input")
		if rawInput == "" {
			return nil, nil
		}
		if maxBodySize > 0 && int64(len(rawInput)) > maxBodySize {
			return nil, trpcgo.NewError(trpcgo.CodePayloadTooLarge, "query input too large")
		}
		return json.RawMessage(rawInput), nil
	}
	body, err := readBody(r, maxBodySize)
	if err != nil {
		return nil, err
	}
	if len(body) == 0 {
		return nil, nil
	}
	return json.RawMessage(body), nil
}

// readBody reads the request body with a size limit.
func readBody(r *http.Request, maxSize int64) ([]byte, error) {
	reader := r.Body
	if maxSize > 0 {
		reader = http.MaxBytesReader(nil, r.Body, maxSize)
	}
	body, err := io.ReadAll(reader)
	if err != nil {
		return nil, trpcgo.NewError(trpcgo.CodePayloadTooLarge, "request body too large")
	}
	return body, nil
}

// isBatchRequest reports whether the request carries ?batch=1.
func isBatchRequest(r *http.Request) bool {
	return r.URL.Query().Get("batch") == "1"
}

// parsePaths extracts procedure paths from the URL without parsing inputs.
func parsePaths(r *http.Request, basePath string) []string {
	rawPath, ok := stripBasePath(r.URL.Path, basePath)
	if !ok || rawPath == "" {
		return nil
	}
	return strings.Split(rawPath, ",")
}

// stripBasePath removes the configured handler base path from an HTTP path.
func stripBasePath(path, basePath string) (string, bool) {
	if basePath == "" {
		return strings.TrimPrefix(path, "/"), true
	}
	if !strings.HasPrefix(basePath, "/") {
		basePath = "/" + basePath
	}
	for len(basePath) > 1 && strings.HasSuffix(basePath, "/") {
		basePath = strings.TrimSuffix(basePath, "/")
	}
	if basePath == "/" {
		return strings.TrimPrefix(path, "/"), true
	}
	if path == basePath {
		return "", true
	}
	prefix := basePath + "/"
	if after, ok := strings.CutPrefix(path, prefix); ok {
		return after, true
	}
	return "", false
}

// jsonSpace is the whitespace JSON allows around a value. Go's other
// whitespace, such as a vertical tab or a no-break space, is not JSON.
const jsonSpace = " \t\r\n"

// batchInputs returns the inputs of a batch of calls by call index from raw,
// a JSON object or null. Strict input rejects an index given twice and a key
// that is not the index of a call; otherwise the last copy wins, as it does
// in json.Unmarshal, and other keys are ignored.
func batchInputs(raw []byte, calls int, strict bool) (map[string]json.RawMessage, error) {
	raw = bytes.Trim(raw, jsonSpace)
	if string(raw) == "null" {
		return nil, nil
	}
	members, rest, ok := gojson.ObjectMembers(raw)
	if !ok || len(rest) > 0 {
		return nil, trpcgo.NewError(trpcgo.CodeParseError, "failed to parse batch input")
	}
	inputs := make(map[string]json.RawMessage, len(members))
	for _, m := range members {
		if strict {
			if _, repeated := inputs[m.Name]; repeated {
				return nil, trpcgo.NewError(trpcgo.CodeBadRequest, fmt.Sprintf("duplicate key %s in batch input", gojson.QuoteKey(m.Name)))
			}
			if index, err := strconv.Atoi(m.Name); err != nil || index < 0 || index >= calls || strconv.Itoa(index) != m.Name {
				return nil, trpcgo.NewError(trpcgo.CodeBadRequest, fmt.Sprintf("key %s in batch input is not the index of a call", gojson.QuoteKey(m.Name)))
			}
		}
		inputs[m.Name] = m.Value
	}
	return inputs, nil
}

// mergeLastEventId sets the lastEventId member of input to the event ID a
// reconnecting client sends in the Last-Event-Id header or, failing that, in
// the query. The ID replaces the value of the last member named exactly
// lastEventId, or is appended when input has none. The rest of input stays
// as the client wrote it, so strict input still rejects a repeated key or one
// spelled in another case; without strict input, Go's decoder keeps
// whichever key for the field comes last. input is returned unchanged when
// it is not a JSON object or null. The merged input must fit in maxSize
// unless that is 0.
func mergeLastEventId(r *http.Request, input json.RawMessage, maxSize int64) (json.RawMessage, error) {
	lastEventId := r.Header.Get("Last-Event-Id")
	if lastEventId == "" {
		query := r.URL.Query()
		lastEventId = cmp.Or(query.Get("lastEventId"), query.Get("Last-Event-Id"))
	}
	if lastEventId == "" {
		return input, nil
	}
	// The ID goes between two pieces of the client's own bytes. Writing its
	// members again would spell their keys as Go does, which can be several
	// times longer.
	before, after := []byte(`{"lastEventId":`), []byte("}")
	if object := bytes.Trim(input, jsonSpace); len(input) > 0 && string(object) != "null" {
		members, rest, ok := gojson.ObjectMembers(object)
		if !ok || len(rest) > 0 {
			return input, nil
		}
		// The object's closing brace is its last byte.
		before, after = object[:len(object)-1], object[len(object)-1:]
		last := -1
		for i, m := range members {
			if m.Name == "lastEventId" {
				last = i
			}
		}
		switch {
		case last >= 0:
			m := members[last]
			before, after = object[:m.Offset], object[m.Offset+len(m.Value):]
		case len(members) > 0:
			before = slices.Concat(before, []byte(`,"lastEventId":`))
		default:
			before = slices.Concat(before, []byte(`"lastEventId":`))
		}
	}
	id, _ := json.Marshal(lastEventId)
	if size := len(before) + len(id) + len(after); maxSize > 0 && int64(size) > maxSize {
		return nil, trpcgo.NewError(trpcgo.CodePayloadTooLarge, "input too large")
	}
	return slices.Concat(before, id, after), nil
}

// ambiguousRequest returns an error for a query string net/url cannot parse,
// for a repeated query parameter or header the handler reads, and for an
// input query parameter the handler does not read, or nil. Go reads the
// first copy of a repeated parameter, drops a pair it cannot parse, and takes
// the input of any request but a GET from its body, while a proxy in front
// of the server may read another.
func ambiguousRequest(r *http.Request) *trpcgo.Error {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return trpcgo.NewError(trpcgo.CodeBadRequest, "invalid query string")
	}
	for _, name := range []string{"input", "batch", "lastEventId", "Last-Event-Id"} {
		if len(query[name]) > 1 {
			return trpcgo.NewError(trpcgo.CodeBadRequest, fmt.Sprintf("repeated query parameter %q", name))
		}
	}
	if r.Method != http.MethodGet && query.Has("input") {
		return trpcgo.NewError(trpcgo.CodeBadRequest, `query parameter "input" on a request that sends its input in the body`)
	}
	if len(r.Header.Values("Last-Event-Id")) > 1 {
		return trpcgo.NewError(trpcgo.CodeBadRequest, `repeated header "Last-Event-Id"`)
	}
	return nil
}
