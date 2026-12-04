package trpcgo_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/befabri/trpcgo"
	"github.com/befabri/trpcgo/trpc"
)

// tRPC's TanStack React Query integration sends direction with every page of
// an infinite query, and browsers resend Last-Event-Id when an EventSource
// reconnects. Strict input drops these keys when the input struct does not
// declare them and keeps rejecting everything else, including a repeated
// reserved key. A field that would receive one only by case fails
// registration, since strict input would reject every such key.

type cursorPageInput struct {
	Limit  int     `json:"limit,omitempty"`
	Cursor *string `json:"cursor,omitempty"`
}

type cursorDirectionInput struct {
	Limit     int     `json:"limit,omitempty"`
	Cursor    *string `json:"cursor,omitempty"`
	Direction string  `json:"direction,omitempty"`
}

type cursorUntaggedDirectionInput struct {
	Cursor    *string `json:"cursor,omitempty"`
	Direction string
}

type offsetPageInput struct {
	Limit int `json:"limit,omitempty"`
	Page  int `json:"page,omitempty"`
}

func echoQuery[I any](t *testing.T, r *trpcgo.Router) {
	t.Helper()
	if err := trpcgo.Query(r, "list", func(ctx context.Context, in I) (I, error) { return in, nil }); err != nil {
		t.Fatal(err)
	}
}

func TestStrictInputInfiniteQueryDirection(t *testing.T) {
	tests := []struct {
		name     string
		register func(*testing.T, *trpcgo.Router)
		input    string
		wantData string
		wantCode string
		wantMsg  string
	}{
		{
			name:     "first page without cursor",
			register: echoQuery[cursorPageInput],
			input:    `{"limit":10,"direction":"forward"}`,
			wantData: `{"limit":10}`,
		},
		{
			name:     "next page with cursor",
			register: echoQuery[cursorPageInput],
			input:    `{"limit":10,"cursor":"abc","direction":"forward"}`,
			wantData: `{"limit":10,"cursor":"abc"}`,
		},
		{
			name:     "pointer input",
			register: echoQuery[*cursorPageInput],
			input:    `{"cursor":"abc","direction":"backward"}`,
			wantData: `{"cursor":"abc"}`,
		},
		{
			name:     "declared direction reaches the handler",
			register: echoQuery[cursorDirectionInput],
			input:    `{"cursor":"abc","direction":"backward"}`,
			wantData: `{"cursor":"abc","direction":"backward"}`,
		},
		{
			name:     "repeated reserved key",
			register: echoQuery[cursorPageInput],
			input:    `{"cursor":"abc","direction":"forward","direction":"backward"}`,
			wantCode: "BAD_REQUEST",
			wantMsg:  `duplicate key "direction" in input`,
		},
		{
			name:     "repeated declared direction",
			register: echoQuery[cursorDirectionInput],
			input:    `{"cursor":"abc","direction":"forward","direction":"backward"}`,
			wantCode: "BAD_REQUEST",
			wantMsg:  `duplicate key "direction" in input`,
		},
		{
			name:     "query without cursor rejects direction",
			register: echoQuery[offsetPageInput],
			input:    `{"limit":10,"direction":"forward"}`,
			wantCode: "BAD_REQUEST",
			wantMsg:  "unknown field in input",
		},
		{
			name:     "other unknown fields are still rejected",
			register: echoQuery[cursorPageInput],
			input:    `{"cursor":"abc","direction":"forward","isAdmin":true}`,
			wantCode: "BAD_REQUEST",
			wantMsg:  "unknown field in input",
		},
		{
			name:     "differently cased key is not the protocol key",
			register: echoQuery[cursorPageInput],
			input:    `{"cursor":"abc","Direction":"forward"}`,
			wantCode: "BAD_REQUEST",
			wantMsg:  "unknown field in input",
		},
		{
			name:     "type mismatch is still reported",
			register: echoQuery[cursorPageInput],
			input:    `{"limit":"ten","direction":"forward"}`,
			wantCode: "BAD_REQUEST",
			wantMsg:  "invalid input type",
		},
		{
			name:     "trailing tokens are still rejected",
			register: echoQuery[cursorPageInput],
			input:    `{"cursor":"abc","direction":"forward"} 1`,
			wantCode: "PARSE_ERROR",
			wantMsg:  "failed to parse input",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := trpcgo.NewRouter()
			tt.register(t, r)
			server := newTestServer(t, trpc.NewHandler(r, "/trpc"))

			resp := mustGet(t, server, "/trpc/list?input="+url.QueryEscape(tt.input))
			envelope := decodeJSON(t, resp)
			if tt.wantCode != "" {
				if code := errorData(t, envelope)["code"]; code != tt.wantCode {
					t.Fatalf("error code = %v, want %s (envelope %v)", code, tt.wantCode, envelope)
				}
				errEnv, _ := envelope["error"].(map[string]any)
				if msg, _ := errEnv["message"].(string); msg != tt.wantMsg {
					t.Errorf("error message = %q, want %q", msg, tt.wantMsg)
				}
				return
			}
			got, err := json.Marshal(resultScalar(t, envelope))
			if err != nil {
				t.Fatal(err)
			}
			var want any
			if err := json.Unmarshal([]byte(tt.wantData), &want); err != nil {
				t.Fatal(err)
			}
			wantJSON, _ := json.Marshal(want)
			if string(got) != string(wantJSON) {
				t.Errorf("handler input = %s, want %s", got, wantJSON)
			}
		})
	}
}

func TestStrictInputMutationRejectsDirection(t *testing.T) {
	r := trpcgo.NewRouter()
	if err := trpcgo.Mutation(r, "archive", func(ctx context.Context, in cursorPageInput) (cursorPageInput, error) {
		return in, nil
	}); err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t, trpc.NewHandler(r, "/trpc"))

	resp := mustPost(t, server, "/trpc/archive", `{"cursor":"abc","direction":"forward"}`)
	envelope := decodeJSON(t, resp)
	if code := errorData(t, envelope)["code"]; code != "BAD_REQUEST" {
		t.Fatalf("error code = %v, want BAD_REQUEST", code)
	}
}

func TestRawCallDropsInfiniteQueryDirection(t *testing.T) {
	r := trpcgo.NewRouter()
	echoQuery[cursorPageInput](t, r)

	result, err := r.RawCall(context.Background(), "list", json.RawMessage(`{"limit":5,"direction":"forward"}`))
	if err != nil {
		t.Fatalf("RawCall: %v", err)
	}
	if got := result.(cursorPageInput); got.Limit != 5 || got.Cursor != nil {
		t.Errorf("handler input = %+v, want limit 5 and no cursor", got)
	}
}

func TestStrictInputDisabledIgnoresDirection(t *testing.T) {
	r := trpcgo.NewRouter(trpcgo.WithStrictInput(false))
	echoQuery[offsetPageInput](t, r)
	server := newTestServer(t, trpc.NewHandler(r, "/trpc"))

	resp := mustGet(t, server, "/trpc/list?input="+url.QueryEscape(`{"page":2,"direction":"forward"}`))
	if data := resultData(t, decodeJSON(t, resp)); data["page"] != float64(2) {
		t.Errorf("handler input = %v, want page 2", data)
	}
}

func TestStrictInputSubscriptionReconnectWithoutLastEventID(t *testing.T) {
	type channelInput struct {
		Channel string `json:"channel"`
	}
	r := trpcgo.NewRouter()
	got := make(chan channelInput, 1)
	if err := trpcgo.Subscribe(r, "events", func(ctx context.Context, in channelInput) (<-chan string, error) {
		got <- in
		ch := make(chan string)
		go func() {
			defer close(ch)
			ch <- "ok"
		}()
		return ch, nil
	}); err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t, trpc.NewHandler(r, "/trpc"))

	req, _ := http.NewRequest("GET", server.URL+"/trpc/events?input="+url.QueryEscape(`{"channel":"general"}`), nil)
	req.Header.Set("Last-Event-Id", "evt-7")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %v)", resp.StatusCode, decodeJSON(t, resp))
	}
	if in := <-got; in.Channel != "general" {
		t.Errorf("handler input = %+v, want channel general", in)
	}
	parseSSEEvents(t, resp, 3)
}

// Strict input would reject every direction or lastEventId key that selects a
// field only by case, including one the server merges from the Last-Event-Id
// header, so strict routers refuse to register such a field. Lenient ones
// bind the key to it.
func TestStrictInputRejectsReservedKeyFieldsAtRegistration(t *testing.T) {
	type untaggedLastEventID struct {
		LastEventId string
	}
	type offsetUntaggedDirection struct {
		Page      int `json:"page"`
		Direction string
	}
	const (
		directionErr   = `trpcgo: query "list": input field Direction receives the "direction" key only by case, which strict input rejects; tag it json:"direction"`
		lastEventIDErr = `trpcgo: subscription "events": input field LastEventId receives the "lastEventId" key only by case, which strict input rejects; tag it json:"lastEventId"`
	)
	subscribe := func(r *trpcgo.Router) error {
		return trpcgo.Subscribe(r, "events", func(ctx context.Context, in untaggedLastEventID) (<-chan string, error) {
			ch := make(chan string, 1)
			ch <- "last=" + in.LastEventId
			close(ch)
			return ch, nil
		})
	}
	query := func(r *trpcgo.Router) error {
		return trpcgo.Query(r, "list", func(ctx context.Context, in cursorUntaggedDirectionInput) (cursorUntaggedDirectionInput, error) {
			return in, nil
		})
	}

	strict := trpcgo.NewRouter()
	if err := query(strict); err == nil || err.Error() != directionErr {
		t.Errorf("Query = %v, want %s", err, directionErr)
	}
	if err := subscribe(strict); err == nil || err.Error() != lastEventIDErr {
		t.Errorf("Subscribe = %v, want %s", err, lastEventIDErr)
	}
	// Without a cursor, tRPC offers no infinite query and sends no direction.
	if err := trpcgo.Query(strict, "offset", func(ctx context.Context, in offsetUntaggedDirection) (int, error) { return in.Page, nil }); err != nil {
		t.Errorf("Query without a cursor = %v, want success", err)
	}

	lenient := trpcgo.NewRouter(trpcgo.WithStrictInput(false))
	if err := query(lenient); err != nil {
		t.Fatal(err)
	}
	if err := subscribe(lenient); err != nil {
		t.Fatal(err)
	}
	for _, merge := range []func() error{
		func() error { return trpcgo.NewRouter().Merge(lenient) },
		func() error { _, err := trpcgo.MergeRouters(lenient); return err },
	} {
		if err := merge(); err == nil || !strings.HasPrefix(err.Error(), "trpcgo: Merge: ") {
			t.Errorf("merging into a strict router = %v, want a Merge error", err)
		}
	}
	if err := trpcgo.NewRouter(trpcgo.WithStrictInput(false)).Merge(lenient); err != nil {
		t.Errorf("merging into a lenient router = %v, want success", err)
	}

	server := newTestServer(t, trpc.NewHandler(lenient, "/trpc"))
	resp := mustGet(t, server, "/trpc/list?input="+url.QueryEscape(`{"cursor":"abc","direction":"forward"}`))
	if data := resultData(t, decodeJSON(t, resp)); data["Direction"] != "forward" {
		t.Errorf("lenient handler input = %v, want the folded direction", data)
	}
	req, _ := http.NewRequest("GET", server.URL+"/trpc/events", nil)
	req.Header.Set("Last-Event-Id", "evt-7")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	events := parseSSEEvents(t, resp, 3)
	if !slices.ContainsFunc(events, func(e sseEvent) bool { return strings.Contains(e.data, "last=evt-7") }) {
		t.Errorf("lenient reconnect events = %+v, want the merged event ID", events)
	}
}

// selfDecodingInput reads its own keys.
type selfDecodingInput struct {
	Topic       string
	LastEventID string
}

func (s *selfDecodingInput) UnmarshalJSON(data []byte) error {
	var keys map[string]string
	if err := json.Unmarshal(data, &keys); err != nil {
		return err
	}
	s.Topic, s.LastEventID = keys["topic"], keys["lastEventId"]
	return nil
}

// selfDecodingResume and selfDecodingPage read a key tRPC clients add into a
// field encoding/json would never give it, so no field declares the key.
type selfDecodingResume struct{ topic, since string }

func (s *selfDecodingResume) UnmarshalJSON(data []byte) error {
	var keys map[string]string
	if err := json.Unmarshal(data, &keys); err != nil {
		return err
	}
	s.topic, s.since = keys["topic"], keys["lastEventId"]
	return nil
}

type selfDecodingPage struct {
	Cursor    string `json:"cursor"`
	direction string
}

func (p *selfDecodingPage) UnmarshalJSON(data []byte) error {
	var keys map[string]string
	if err := json.Unmarshal(data, &keys); err != nil {
		return err
	}
	p.Cursor, p.direction = keys["cursor"], keys["direction"]
	return nil
}

// The router cannot tell which keys an input that decodes itself reads, so it
// neither judges the input's fields at registration nor removes the keys
// tRPC clients add.
func TestStrictInputLeavesSelfDecodingInputsTheirKeys(t *testing.T) {
	r := trpcgo.NewRouter()
	inputs := make(chan selfDecodingInput, 1)
	if err := trpcgo.Subscribe(r, "events", func(ctx context.Context, input selfDecodingInput) (<-chan string, error) {
		inputs <- input
		ch := make(chan string)
		close(ch)
		return ch, nil
	}); err != nil {
		t.Fatalf("registering an input with an untagged LastEventID field that decodes itself: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/trpc/events?input="+url.QueryEscape(`{"topic":"t"}`), nil)
	req.Header.Set("Last-Event-Id", "42")
	rec := httptest.NewRecorder()
	trpc.NewHandler(r, "/trpc").ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if input := <-inputs; input != (selfDecodingInput{Topic: "t", LastEventID: "42"}) {
		t.Fatalf("input = %+v, want the topic and the event ID", input)
	}

	// From an input encoding/json decodes, both keys would be removed here:
	// no field declares lastEventId, and one declares cursor without
	// direction.
	resumes := make(chan selfDecodingResume, 1)
	trpcgo.MustSubscribe(r, "resume", func(ctx context.Context, input selfDecodingResume) (<-chan string, error) {
		resumes <- input
		ch := make(chan string)
		close(ch)
		return ch, nil
	})
	pages := make(chan selfDecodingPage, 1)
	trpcgo.MustQuery(r, "page", func(ctx context.Context, input selfDecodingPage) (string, error) {
		pages <- input
		return "", nil
	})
	h := trpc.NewHandler(r, "/trpc")
	req = httptest.NewRequest(http.MethodGet, "/trpc/resume?input="+url.QueryEscape(`{"topic":"t"}`), nil)
	req.Header.Set("Last-Event-Id", "42")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("resume: status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if input := <-resumes; input != (selfDecodingResume{topic: "t", since: "42"}) {
		t.Errorf("resume: input = %+v, want the topic and the event ID", input)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/trpc/page?input="+url.QueryEscape(`{"cursor":"c","direction":"backward"}`), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("page: status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if input := <-pages; input != (selfDecodingPage{Cursor: "c", direction: "backward"}) {
		t.Errorf("page: input = %+v, want the cursor and the direction", input)
	}
}
