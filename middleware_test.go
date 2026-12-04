package trpcgo_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/befabri/trpcgo"
	"github.com/befabri/trpcgo/trpc"
)

func TestMiddlewareOrdering(t *testing.T) {
	var calls []string

	router := trpcgo.NewRouter()
	router.Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
		return func(ctx context.Context, input any) (any, error) {
			calls = append(calls, "global-1")
			return next(ctx, input)
		}
	})
	router.Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
		return func(ctx context.Context, input any) (any, error) {
			calls = append(calls, "global-2")
			return next(ctx, input)
		}
	})

	trpcgo.VoidQuery(router, "test", func(ctx context.Context) (string, error) {
		calls = append(calls, "handler")
		return "ok", nil
	}, trpcgo.Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
		return func(ctx context.Context, input any) (any, error) {
			calls = append(calls, "per-proc")
			return next(ctx, input)
		}
	}))

	server := newTestServer(t, trpc.NewHandler(router, "/trpc"))

	resp := mustGet(t, server, "/trpc/test")
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	want := []string{"global-1", "global-2", "per-proc", "handler"}
	if len(calls) != len(want) {
		t.Fatalf("middleware calls = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("middleware call[%d] = %q, want %q (full: %v)", i, calls[i], want[i], calls)
		}
	}
}

func TestMiddlewareShortCircuit(t *testing.T) {
	handlerReached := false

	router := trpcgo.NewRouter()
	router.Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
		return func(ctx context.Context, input any) (any, error) {
			return nil, trpcgo.NewError(trpcgo.CodeUnauthorized, "denied by middleware")
		}
	})
	trpcgo.VoidQuery(router, "secret", func(ctx context.Context) (string, error) {
		handlerReached = true
		return "secret", nil
	})

	server := newTestServer(t, trpc.NewHandler(router, "/trpc"))

	resp := mustGet(t, server, "/trpc/secret")
	if resp.StatusCode != 401 {
		_ = resp.Body.Close()
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}

	ed := errorData(t, decodeJSON(t, resp))
	if ed["code"] != "UNAUTHORIZED" {
		t.Errorf("error code = %v, want UNAUTHORIZED", ed["code"])
	}
	if handlerReached {
		t.Error("handler should not have been called when middleware short-circuits")
	}
}

func TestMiddlewareContextPropagation(t *testing.T) {
	type ctxKey string

	router := trpcgo.NewRouter()
	router.Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
		return func(ctx context.Context, input any) (any, error) {
			return next(context.WithValue(ctx, ctxKey("user"), "admin"), input)
		}
	})
	trpcgo.VoidQuery(router, "whoami", func(ctx context.Context) (string, error) {
		return ctx.Value(ctxKey("user")).(string), nil
	})

	server := newTestServer(t, trpc.NewHandler(router, "/trpc"))

	resp := mustGet(t, server, "/trpc/whoami")
	if resp.StatusCode != 200 {
		_ = resp.Body.Close()
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if got := resultScalar(t, decodeJSON(t, resp)); got != "admin" {
		t.Fatalf("result.data = %v, want admin", got)
	}
}

func TestOnErrorCallback(t *testing.T) {
	var mu sync.Mutex
	var gotPath string
	var gotCode trpcgo.ErrorCode

	router := trpcgo.NewRouter(trpcgo.WithOnError(func(ctx context.Context, err *trpcgo.Error, path string) {
		mu.Lock()
		defer mu.Unlock()
		gotPath = path
		gotCode = err.Code
	}))
	trpcgo.VoidQuery(router, "fail", func(ctx context.Context) (string, error) {
		return "", trpcgo.NewError(trpcgo.CodeForbidden, "nope")
	})

	server := newTestServer(t, trpc.NewHandler(router, "/trpc"))

	resp := mustGet(t, server, "/trpc/fail")
	_ = resp.Body.Close()

	mu.Lock()
	defer mu.Unlock()
	if gotPath != "fail" {
		t.Errorf("onError path = %q, want fail", gotPath)
	}
	if gotCode != trpcgo.CodeForbidden {
		t.Errorf("onError code = %v, want CodeForbidden", gotCode)
	}
}

func TestOnErrorNotCalledOnSuccess(t *testing.T) {
	called := false
	router := trpcgo.NewRouter(trpcgo.WithOnError(func(ctx context.Context, err *trpcgo.Error, path string) {
		called = true
	}))
	trpcgo.VoidQuery(router, "ok", func(ctx context.Context) (string, error) {
		return "fine", nil
	})

	server := newTestServer(t, trpc.NewHandler(router, "/trpc"))

	resp := mustGet(t, server, "/trpc/ok")
	_ = resp.Body.Close()

	if called {
		t.Error("onError should not be called when procedure succeeds")
	}
}

func TestCustomContextCreator(t *testing.T) {
	type ctxKey string

	router := trpcgo.NewRouter(trpcgo.WithContextCreator(func(ctx context.Context, r *http.Request) context.Context {
		return context.WithValue(ctx, ctxKey("reqID"), "req-42")
	}))
	trpcgo.VoidQuery(router, "reqid", func(ctx context.Context) (string, error) {
		return ctx.Value(ctxKey("reqID")).(string), nil
	})

	server := newTestServer(t, trpc.NewHandler(router, "/trpc"))

	resp := mustGet(t, server, "/trpc/reqid")
	if resp.StatusCode != 200 {
		_ = resp.Body.Close()
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if got := resultScalar(t, decodeJSON(t, resp)); got != "req-42" {
		t.Fatalf("result.data = %v, want req-42", got)
	}
}

func TestContextCreatorCancellationPropagation(t *testing.T) {
	// Regression: if createContext returns a context NOT derived from r.Context(),
	// SSE subscriptions must still cancel when the client disconnects.
	type ctxKey string
	cancelled := make(chan struct{})

	router := trpcgo.NewRouter(trpcgo.WithContextCreator(func(ctx context.Context, r *http.Request) context.Context {
		// Deliberately not derived from ctx — tests mergeContexts safety net.
		return context.WithValue(t.Context(), ctxKey("user"), "alice")
	}))

	trpcgo.VoidSubscribe(router, "hang", func(ctx context.Context) (<-chan string, error) {
		// Verify the user value was carried through.
		if ctx.Value(ctxKey("user")) != "alice" {
			t.Error("missing user value in context")
		}
		ch := make(chan string)
		go func() {
			defer close(ch)
			// Block until context is cancelled (client disconnect).
			<-ctx.Done()
			close(cancelled)
		}()
		return ch, nil
	})

	server := newTestServer(t, trpc.NewHandler(router, "/trpc"))

	// Start SSE connection then immediately close it.
	resp, err := http.Get(server.URL + "/trpc/hang")
	if err != nil {
		t.Fatal(err)
	}
	// Read the "connected" event to confirm the subscription started.
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		if strings.Contains(scanner.Text(), "connected") {
			break
		}
	}
	// Close = client disconnect.
	_ = resp.Body.Close()

	// The subscription goroutine should be cancelled promptly.
	select {
	case <-cancelled:
		// Success — cancellation propagated.
	case <-time.After(3 * time.Second):
		t.Fatal("subscription was not cancelled after client disconnect (context not propagated)")
	}
}

func TestProcedureOptionUsePlusWithMeta(t *testing.T) {
	var gotMeta trpcgo.ProcedureMeta
	mwCalled := false

	router := trpcgo.NewRouter()
	trpcgo.VoidQuery(router, "both", func(ctx context.Context) (string, error) {
		pm, _ := trpcgo.GetProcedureMeta(ctx)
		gotMeta = pm
		return "ok", nil
	},
		trpcgo.Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
			return func(ctx context.Context, input any) (any, error) {
				mwCalled = true
				return next(ctx, input)
			}
		}),
		trpcgo.WithMeta(map[string]string{"role": "admin"}),
	)

	server := newTestServer(t, trpc.NewHandler(router, "/trpc"))

	resp := mustGet(t, server, "/trpc/both")
	_ = resp.Body.Close()

	if !mwCalled {
		t.Error("per-procedure middleware was not called")
	}
	m, ok := gotMeta.Meta.(map[string]string)
	if !ok {
		t.Fatalf("Meta type = %T, want map[string]string", gotMeta.Meta)
	}
	if m["role"] != "admin" {
		t.Errorf("Meta[role] = %q, want %q", m["role"], "admin")
	}
}

func TestProcedureBuilderMiddlewareOrder(t *testing.T) {
	// Middleware registered via Procedure().Use() must execute in the same order
	// as middleware registered directly with Use() on the same call.
	var orderA, orderB []string

	mw := func(tag string, out *[]string) trpcgo.Middleware {
		return func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
			return func(ctx context.Context, input any) (any, error) {
				*out = append(*out, tag)
				return next(ctx, input)
			}
		}
	}

	// Path A: flat Use() on registration call
	routerA := trpcgo.NewRouter()
	trpcgo.MustVoidQuery(routerA, "ping", func(ctx context.Context) (string, error) {
		return "ok", nil
	}, trpcgo.Use(mw("1", &orderA), mw("2", &orderA)))

	// Path B: Procedure().Use() builder
	base := trpcgo.Procedure().Use(mw("1", &orderB), mw("2", &orderB))
	routerB := trpcgo.NewRouter()
	trpcgo.MustVoidQuery(routerB, "ping", func(ctx context.Context) (string, error) {
		return "ok", nil
	}, base)

	call := func(r *trpcgo.Router) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/trpc/ping", nil)
		req.Header.Set("Accept", "application/json")
		w := httptest.NewRecorder()
		trpc.NewHandler(r, "/trpc").ServeHTTP(w, req)
	}

	call(routerA)
	call(routerB)

	if !slices.Equal(orderA, orderB) {
		t.Errorf("middleware order mismatch: flat=%v builder=%v", orderA, orderB)
	}
}

func TestProcedureBuilderImmutable(t *testing.T) {
	// Chaining on a builder must not modify the original.
	base := trpcgo.Procedure().Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
		return next
	})

	var calls int
	extraMW := func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
		return func(ctx context.Context, input any) (any, error) {
			calls++
			return next(ctx, input)
		}
	}

	derived := base.Use(extraMW)

	// Register using base (should not run extraMW)
	r := trpcgo.NewRouter()
	trpcgo.MustVoidQuery(r, "a", func(ctx context.Context) (string, error) { return "ok", nil }, base)
	trpcgo.MustVoidQuery(r, "b", func(ctx context.Context) (string, error) { return "ok", nil }, derived)

	do := func(path string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/trpc/"+path, nil)
		req.Header.Set("Accept", "application/json")
		w := httptest.NewRecorder()
		trpc.NewHandler(r, "/trpc").ServeHTTP(w, req)
	}

	calls = 0
	do("a")
	if calls != 0 {
		t.Errorf("base procedure ran extraMW (calls=%d); builder is not immutable", calls)
	}

	calls = 0
	do("b")
	if calls != 1 {
		t.Errorf("derived procedure should run extraMW once, got calls=%d", calls)
	}
}

func TestProcedureBuilderComposesWithOtherOpts(t *testing.T) {
	// A builder and a plain WithMeta() can be passed together; both apply.
	type role struct{ Admin bool }

	var gotMeta any
	r := trpcgo.NewRouter()
	r.Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
		return func(ctx context.Context, input any) (any, error) {
			m, _ := trpcgo.GetProcedureMeta(ctx)
			gotMeta = m.Meta
			return next(ctx, input)
		}
	})

	base := trpcgo.Procedure().Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc { return next })
	trpcgo.MustVoidQuery(r, "check", func(ctx context.Context) (string, error) {
		return "ok", nil
	}, base, trpcgo.WithMeta(role{Admin: true}))

	req := httptest.NewRequest(http.MethodGet, "/trpc/check", nil)
	req.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	trpc.NewHandler(r, "/trpc").ServeHTTP(w, req)

	meta, ok := gotMeta.(role)
	if !ok || !meta.Admin {
		t.Errorf("expected meta role{Admin:true}, got %v", gotMeta)
	}
}

func TestProcedureBuilderNestedComposition(t *testing.T) {
	// Procedure(base) inherits base's middleware; further Use() appends to it.
	var order []string
	mw := func(tag string) trpcgo.Middleware {
		return func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
			return func(ctx context.Context, input any) (any, error) {
				order = append(order, tag)
				return next(ctx, input)
			}
		}
	}

	base := trpcgo.Procedure().Use(mw("auth"))
	admin := trpcgo.Procedure(base).Use(mw("admin"))

	r := trpcgo.NewRouter()
	trpcgo.MustVoidQuery(r, "admin.action", func(ctx context.Context) (string, error) {
		return "ok", nil
	}, admin)

	req := httptest.NewRequest(http.MethodGet, "/trpc/admin.action", nil)
	req.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	trpc.NewHandler(r, "/trpc").ServeHTTP(w, req)

	want := []string{"auth", "admin"}
	if !slices.Equal(order, want) {
		t.Errorf("middleware order = %v, want %v", order, want)
	}
}

func TestProcedureOptionNilIgnored(t *testing.T) {
	r := trpcgo.NewRouter()

	var nilOpt trpcgo.ProcedureOption
	trpcgo.MustVoidQuery(r, "ping", func(ctx context.Context) (string, error) {
		return "ok", nil
	}, nilOpt)

	resp := mustGet(t, newTestServer(t, trpc.NewHandler(r, "/trpc")), "/trpc/ping")
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
}

func TestProcedureBuilderNilReceiverIgnored(t *testing.T) {
	r := trpcgo.NewRouter()

	var base *trpcgo.ProcedureBuilder
	trpcgo.MustVoidQuery(r, "ping", func(ctx context.Context) (string, error) {
		return "ok", nil
	}, base, trpcgo.WithMeta("ok"))

	resp := mustGet(t, newTestServer(t, trpc.NewHandler(r, "/trpc")), "/trpc/ping")
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
}

func TestProcedureBuilderContainsNilOptionIgnored(t *testing.T) {
	r := trpcgo.NewRouter()

	var calls int
	mw := func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
		return func(ctx context.Context, input any) (any, error) {
			calls++
			return next(ctx, input)
		}
	}

	var nilOpt trpcgo.ProcedureOption
	base := trpcgo.Procedure(nilOpt, trpcgo.Use(mw))
	trpcgo.MustVoidQuery(r, "ping", func(ctx context.Context) (string, error) {
		return "ok", nil
	}, base)

	resp := mustGet(t, newTestServer(t, trpc.NewHandler(r, "/trpc")), "/trpc/ping")
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if calls != 1 {
		t.Fatalf("middleware calls = %d, want 1", calls)
	}
}

func TestMiddlewareChainsSharedAcrossCallPaths(t *testing.T) {
	r := trpcgo.NewRouter()
	builds := 0
	r.Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
		builds++
		generation := builds
		return func(ctx context.Context, input any) (any, error) {
			v, err := next(ctx, input)
			return fmt.Sprintf("%d:%v", generation, v), err
		}
	})
	trpcgo.MustVoidQuery(r, "ping", func(context.Context) (string, error) { return "pong", nil })
	snapshot := r.BuildProcedureMap()
	entry, _ := snapshot.Lookup("ping")
	for range 5 {
		got, err := r.RawCall(t.Context(), "ping", nil)
		if err != nil || got != "1:pong" {
			t.Fatalf("RawCall=(%v,%v); chain was rebuilt", got, err)
		}
		got, err = r.ExecuteEntry(t.Context(), entry, nil)
		if err != nil || got != "1:pong" {
			t.Fatalf("ExecuteEntry=(%v,%v)", got, err)
		}
		if r.BuildProcedureMap() != snapshot {
			t.Fatal("unchanged router rebuilt its snapshot")
		}
	}
	if builds != 1 {
		t.Fatalf("middleware constructed %d times", builds)
	}
	r.Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc { return next })
	updated := r.BuildProcedureMap()
	if updated == snapshot || builds != 2 {
		t.Fatalf("middleware change did not invalidate cache: builds=%d", builds)
	}
	got, err := r.RawCall(t.Context(), "ping", nil)
	if err != nil || got != "2:pong" {
		t.Fatalf("updated RawCall=(%v,%v)", got, err)
	}
	got, err = r.ExecuteEntry(t.Context(), entry, nil)
	if err != nil || got != "1:pong" {
		t.Fatalf("existing snapshot mutated: (%v,%v)", got, err)
	}
	trpcgo.MustVoidQuery(r, "new", func(context.Context) (string, error) { return "new", nil })
	if _, ok := r.BuildProcedureMap().Lookup("new"); !ok {
		t.Fatal("registration missing from refreshed snapshot")
	}
	source := trpcgo.NewRouter()
	trpcgo.MustVoidQuery(source, "merged", func(context.Context) (string, error) { return "merged", nil })
	if err := r.Merge(source); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.BuildProcedureMap().Lookup("merged"); !ok {
		t.Fatal("merge missing from refreshed snapshot")
	}
}

// A procedure keeps its middleware chain while the router changes around it,
// so what middleware holds for the procedure, here a call budget, outlasts a
// procedure, a guard or a merge that comes later. A handler serves the router
// as it changes, and building every chain anew would reset the budget each
// time.
func TestMiddlewareWrapsAProcedureOnce(t *testing.T) {
	budget := func(calls int64) trpcgo.Middleware {
		return func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
			var used atomic.Int64 // one for each procedure
			return func(ctx context.Context, input any) (any, error) {
				if used.Add(1) > calls {
					return nil, trpcgo.NewError(trpcgo.CodeTooManyRequests, "slow down")
				}
				return next(ctx, input)
			}
		}
	}
	ping := func(context.Context) (string, error) { return "pong", nil }
	r := trpcgo.NewRouter()
	r.Use(budget(2))
	trpcgo.MustVoidQuery(r, "ping", ping)
	h := trpc.NewHandler(r, "/trpc")
	status := func(path string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/trpc/"+path, nil))
		return rec.Code
	}
	if got, want := [3]int{status("ping"), status("ping"), status("ping")}, [3]int{200, 200, 429}; got != want {
		t.Fatalf("statuses = %v, want %v", got, want)
	}

	trpcgo.MustVoidQuery(r, "late", ping)
	r.UseGuard(func(ctx context.Context) (context.Context, error) { return ctx, nil })
	source := trpcgo.NewRouter()
	trpcgo.MustVoidQuery(source, "merged", ping)
	if err := r.Merge(source); err != nil {
		t.Fatal(err)
	}
	if code := status("ping"); code != http.StatusTooManyRequests {
		t.Errorf("ping after the router changed: status = %d, want 429: its budget was reset", code)
	}
	for _, path := range []string{"late", "merged"} {
		if code := status(path); code != http.StatusOK {
			t.Errorf("%s: status = %d, want 200 from a budget of its own", path, code)
		}
	}
}

// Calls that find the router changed build its procedures once between them.
// Middleware is application code, which need not be safe to run twice at
// once.
func TestMiddlewareWrapsOneProcedureAtATime(t *testing.T) {
	var runs, running atomic.Int64
	var overlapped atomic.Bool
	r := trpcgo.NewRouter()
	r.Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
		runs.Add(1)
		if running.Add(1) > 1 {
			overlapped.Store(true)
		}
		time.Sleep(time.Millisecond)
		running.Add(-1)
		return next
	})
	trpcgo.MustVoidQuery(r, "ping", func(context.Context) (string, error) { return "pong", nil })
	r.BuildProcedureMap()

	// More global middleware wraps every procedure again.
	r.Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc { return next })
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if _, err := r.RawCall(t.Context(), "ping", nil); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := runs.Load(); n != 2 || overlapped.Load() {
		t.Errorf("middleware wrapped the procedure %d times, at once = %v; want twice, one after the other", n, overlapped.Load())
	}
}

// A middleware that calls its router while it wraps a procedure asks for the
// procedures it is itself part of building. The router says so. Waiting would
// never end, and neither would any request after it.
func TestMiddlewareCallingItsRouterWhileWrappingPanics(t *testing.T) {
	for name, call := range map[string]func(*trpcgo.Router){
		"BuildProcedureMap": func(r *trpcgo.Router) { r.BuildProcedureMap() },
		"RawCall":           func(r *trpcgo.Router) { _, _ = r.RawCall(context.Background(), "ping", nil) },
		"NewHandler":        func(r *trpcgo.Router) { trpc.NewHandler(r, "/trpc") },
	} {
		t.Run(name, func(t *testing.T) {
			r := trpcgo.NewRouter()
			r.Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
				call(r)
				return next
			})
			trpcgo.MustVoidQuery(r, "ping", func(context.Context) (string, error) { return "pong", nil })
			panicked := make(chan any, 1)
			go func() {
				defer func() { panicked <- recover() }()
				r.BuildProcedureMap()
			}()
			select {
			case value := <-panicked:
				if value == nil || !strings.Contains(fmt.Sprint(value), "while it wraps a procedure") {
					t.Fatalf("panic = %v, want one naming the middleware's call", value)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the router waited for the procedures it was building")
			}
		})
	}

	// Another router is not the one being built. A middleware may call it,
	// and waits its turn when that router is being built elsewhere.
	other := trpcgo.NewRouter()
	wrapping, finish := make(chan struct{}), make(chan struct{})
	other.Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
		close(wrapping)
		<-finish
		return next
	})
	trpcgo.MustVoidQuery(other, "ping", func(context.Context) (string, error) { return "pong", nil })
	go other.BuildProcedureMap()
	<-wrapping
	caller := trpcgo.NewRouter()
	caller.Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
		time.AfterFunc(20*time.Millisecond, func() { close(finish) })
		if _, ok := other.BuildProcedureMap().Lookup("ping"); !ok {
			t.Error("the other router's procedures lack ping")
		}
		return next
	})
	trpcgo.MustVoidQuery(caller, "ping", func(context.Context) (string, error) { return "pong", nil })
	caller.BuildProcedureMap()

	// Changing the router from a middleware is not a call into it.
	r := trpcgo.NewRouter()
	var once sync.Once
	r.Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
		once.Do(func() {
			r.UseGuard(func(ctx context.Context) (context.Context, error) { return ctx, nil })
			trpcgo.MustVoidQuery(r, "late", func(context.Context) (string, error) { return "late", nil })
		})
		return next
	})
	trpcgo.MustVoidQuery(r, "ping", func(context.Context) (string, error) { return "pong", nil })
	for _, path := range []string{"ping", "late"} {
		if _, err := r.RawCall(t.Context(), path, nil); err != nil {
			t.Errorf("%s after a middleware changed the router: %v", path, err)
		}
	}
}

// guardedInput records every call to its JSON decoder.
type guardedInput struct {
	Name string `json:"name" validate:"required"`
}

var guardedDecodes atomic.Int32

func (g *guardedInput) UnmarshalJSON(data []byte) error {
	guardedDecodes.Add(1)
	var raw struct {
		Name string `json:"name"`
	}
	err := json.Unmarshal(data, &raw)
	g.Name = raw.Name
	return err
}

type guardUserKey struct{}

func requireGuardUser(ctx context.Context) (context.Context, error) {
	if ctx.Value(guardUserKey{}) == nil {
		return nil, trpcgo.NewError(trpcgo.CodeUnauthorized, "login required")
	}
	return ctx, nil
}

// A guard rejects a call before any of its input is read: the input's own
// decoder, the validator, the middleware, and the handler never run, and a
// client sending invalid input learns only that it must authenticate.
func TestGuardRunsBeforeInputIsRead(t *testing.T) {
	var validated, middleware, handled atomic.Int32
	r := trpcgo.NewRouter(trpcgo.WithValidator(func(any) error {
		validated.Add(1)
		return nil
	}))
	r.Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
		return func(ctx context.Context, input any) (any, error) {
			middleware.Add(1)
			return next(ctx, input)
		}
	})
	trpcgo.MustMutation(r, "item.create", func(ctx context.Context, in guardedInput) (string, error) {
		handled.Add(1)
		return in.Name, nil
	}, trpcgo.UseGuard(requireGuardUser))
	h := trpc.NewHandler(r, "/trpc")

	guardedDecodes.Store(0)
	for _, body := range []string{`{"name":"a"}`, `{"name":`, `{"unknown":1}`} {
		req := httptest.NewRequest(http.MethodPost, "/trpc/item.create", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: status = %d, want 401: %s", body, rec.Code, rec.Body.String())
		}
	}
	if n := guardedDecodes.Load() + validated.Load() + middleware.Load() + handled.Load(); n != 0 {
		t.Fatalf("rejected calls ran decode=%d validate=%d middleware=%d handler=%d", guardedDecodes.Load(), validated.Load(), middleware.Load(), handled.Load())
	}

	ctx := context.WithValue(t.Context(), guardUserKey{}, "alice")
	if got, err := r.RawCall(ctx, "item.create", []byte(`{"name":"a"}`)); err != nil || got != "a" {
		t.Fatalf("admitted call = (%v, %v), want a", got, err)
	}
	if guardedDecodes.Load() != 1 || validated.Load() != 1 || middleware.Load() != 1 || handled.Load() != 1 {
		t.Fatal("an admitted call must decode, validate, and run its middleware and handler once")
	}
}

func TestGuardOrderAndContext(t *testing.T) {
	type key struct{}
	var calls []string
	guard := func(name string) trpcgo.Guard {
		return func(ctx context.Context) (context.Context, error) {
			before, _ := ctx.Value(key{}).(string)
			calls = append(calls, name+"<"+before)
			return context.WithValue(ctx, key{}, name), nil
		}
	}
	r := trpcgo.NewRouter()
	r.UseGuard(guard("global-1"))
	r.Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
		return func(ctx context.Context, input any) (any, error) {
			calls = append(calls, "middleware<"+ctx.Value(key{}).(string))
			return next(ctx, input)
		}
	})
	r.UseGuard(guard("global-2"))
	base := trpcgo.Procedure().UseGuard(guard("builder"))
	trpcgo.MustQuery(r, "ping", func(ctx context.Context, in string) (string, error) {
		calls = append(calls, "handler<"+ctx.Value(key{}).(string))
		return in, nil
	}, base, trpcgo.UseGuard(guard("option"), func(ctx context.Context) (context.Context, error) {
		return nil, nil // keeps the context it was given
	}))

	if _, err := r.RawCall(t.Context(), "ping", []byte(`"x"`)); err != nil {
		t.Fatal(err)
	}
	want := []string{"global-1<", "global-2<global-1", "builder<global-2", "option<builder", "middleware<option", "handler<option"}
	if !slices.Equal(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}

	// Siblings derived from one builder keep their own guards.
	calls = nil
	pass := func(ctx context.Context) (string, error) { return "ok", nil }
	trpcgo.MustVoidQuery(r, "base", pass, base)
	trpcgo.MustVoidQuery(r, "left", pass, base.UseGuard(guard("left")))
	trpcgo.MustVoidQuery(r, "right", pass, base.UseGuard(guard("right")))
	for _, path := range []string{"base", "left", "right"} {
		if _, err := r.RawCall(t.Context(), path, nil); err != nil {
			t.Fatal(err)
		}
	}
	want = []string{
		"global-1<", "global-2<global-1", "builder<global-2", "middleware<builder",
		"global-1<", "global-2<global-1", "builder<global-2", "left<builder", "middleware<left",
		"global-1<", "global-2<global-1", "builder<global-2", "right<builder", "middleware<right",
	}
	if !slices.Equal(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
}

// A nil guard would panic on every call, so it is refused at startup.
func TestGuardNilFailsAtRegistration(t *testing.T) {
	r := trpcgo.NewRouter()
	pass := func(context.Context) (string, error) { return "ok", nil }
	for name, opt := range map[string]trpcgo.ProcedureOption{
		"option":  trpcgo.UseGuard(requireGuardUser, nil),
		"builder": trpcgo.Procedure().UseGuard(nil),
	} {
		if err := trpcgo.VoidQuery(r, name, pass, opt); err == nil || !strings.Contains(err.Error(), "nil guard") {
			t.Errorf("%s: err = %v, want a nil guard error", name, err)
		}
		if _, ok := r.BuildProcedureMap().Lookup(name); ok {
			t.Errorf("%s: procedure registered with a nil guard", name)
		}
	}
	defer func() {
		if recover() == nil {
			t.Fatal("Router.UseGuard(nil) did not panic")
		}
	}()
	r.UseGuard(nil)
}

// Admit lets a protocol handler run a call's guards before it commits
// resources to the call. It admits one execution of one procedure: a second
// execution, a call to another procedure, and a call made inside the admitted
// one all run their guards.
func TestAdmitRunsGuardsOnce(t *testing.T) {
	type nestedKey struct{}
	var guarded []string
	r := trpcgo.NewRouter()
	r.UseGuard(func(ctx context.Context) (context.Context, error) {
		meta, _ := trpcgo.GetProcedureMeta(ctx)
		guarded = append(guarded, meta.Path)
		return ctx, nil
	})
	trpcgo.MustVoidQuery(r, "other", func(context.Context) (string, error) { return "other", nil })
	trpcgo.MustVoidQuery(r, "self", func(ctx context.Context) (string, error) {
		if ctx.Value(nestedKey{}) != nil {
			return "nested", nil
		}
		return trpcgo.Call[any, string](r, context.WithValue(ctx, nestedKey{}, true), "self", nil)
	})
	procs := r.BuildProcedureMap()
	self, _ := procs.Lookup("self")
	other, _ := procs.Lookup("other")
	ctx := trpcgo.WithProcedureMeta(t.Context(), trpcgo.ProcedureMeta{Path: "self", Type: trpcgo.ProcedureQuery})

	admitted, err := r.Admit(ctx, self)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.ExecuteEntry(admitted, self, nil); err != nil || got != "nested" {
		t.Fatalf("ExecuteEntry = (%v, %v)", got, err)
	}
	if !slices.Equal(guarded, []string{"self", "self"}) {
		t.Fatalf("guards ran for %v, want self on admission and on the nested call", guarded)
	}
	guarded = nil
	if _, err := r.ExecuteEntry(admitted, self, nil); err != nil {
		t.Fatal(err)
	}
	otherCtx := trpcgo.WithProcedureMeta(admitted, trpcgo.ProcedureMeta{Path: "other", Type: trpcgo.ProcedureQuery})
	if _, err := r.ExecuteEntry(otherCtx, other, nil); err != nil {
		t.Fatal(err)
	}
	if want := []string{"self", "self", "other"}; !slices.Equal(guarded, want) {
		t.Fatalf("guards ran for %v, want %v", guarded, want)
	}

	// An admission of one procedure admits no other, also while it is unused.
	guarded = nil
	fresh, err := r.Admit(ctx, self)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.ExecuteEntry(trpcgo.WithProcedureMeta(fresh, trpcgo.ProcedureMeta{Path: "other", Type: trpcgo.ProcedureQuery}), other, nil); err != nil {
		t.Fatal(err)
	}
	if want := []string{"self", "other"}; !slices.Equal(guarded, want) {
		t.Fatalf("guards ran for %v, want %v: the admission of self skipped the guards of other", guarded, want)
	}

	r2 := trpcgo.NewRouter()
	r2.UseGuard(func(context.Context) (context.Context, error) { panic("guard panic") })
	trpcgo.MustVoidQuery(r2, "p", func(context.Context) (string, error) { return "", nil })
	p, _ := r2.BuildProcedureMap().Lookup("p")
	_, err = r2.Admit(t.Context(), p)
	var trpcErr *trpcgo.Error
	var panicErr *trpcgo.PanicError
	if !errors.As(err, &trpcErr) || trpcErr.Code != trpcgo.CodeInternalServerError || !errors.As(err, &panicErr) {
		t.Fatalf("Admit with a panicking guard = %v, want INTERNAL_SERVER_ERROR with a PanicError", err)
	}
}

// A merged procedure keeps the global guards of the router it came from,
// which a merge must not drop, and a guard added to the merging router later
// guards it too.
func TestGuardsOfMergedProcedures(t *testing.T) {
	reject := func(context.Context) (context.Context, error) {
		return nil, trpcgo.NewError(trpcgo.CodeForbidden, "no")
	}
	var order []string
	record := func(name string) trpcgo.Guard {
		return func(ctx context.Context) (context.Context, error) {
			order = append(order, name)
			return ctx, nil
		}
	}
	admin := trpcgo.NewRouter()
	admin.UseGuard(reject)
	trpcgo.MustVoidQuery(admin, "admin.ban", func(context.Context) (string, error) { return "banned", nil })
	public := trpcgo.NewRouter()
	public.UseGuard(record("source"))
	trpcgo.MustVoidQuery(public, "open", func(context.Context) (string, error) { return "open", nil }, trpcgo.UseGuard(record("own")))
	trpcgo.MustVoidQuery(public, "closed", func(context.Context) (string, error) { return "closed", nil }, trpcgo.UseGuard(reject))
	r := trpcgo.NewRouter()
	r.UseGuard(record("destination"))
	if err := r.Merge(admin, public); err != nil {
		t.Fatal(err)
	}
	// Guards a source gets after the merge stay with it.
	public.UseGuard(reject)
	h := trpc.NewHandler(r, "/trpc")

	serve := func(path string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/trpc/"+path, nil))
		return rec.Code
	}
	if code := serve("open"); code != http.StatusOK {
		t.Fatalf("open: status = %d, want 200", code)
	}
	if want := []string{"destination", "source", "own"}; !slices.Equal(order, want) {
		t.Fatalf("guards ran as %v, want %v", order, want)
	}
	if code := serve("closed"); code != http.StatusForbidden {
		t.Fatalf("closed: status = %d, want 403 from its own guard", code)
	}
	if code := serve("admin.ban"); code != http.StatusForbidden {
		t.Fatalf("admin.ban: status = %d, want 403 from the global guard of the router it was merged from", code)
	}
	r.UseGuard(reject)
	if code := serve("open"); code != http.StatusForbidden {
		t.Fatalf("open: status = %d, want 403 from a guard added after the handler was created", code)
	}
	if _, err := r.RawCall(t.Context(), "open", nil); err == nil {
		t.Fatal("RawCall skipped a guard added after the handler was created")
	}

	merged, err := trpcgo.MergeRouters(admin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := merged.RawCall(t.Context(), "admin.ban", nil); err == nil {
		t.Fatal("MergeRouters dropped the source router's global guard")
	}
	if err := r.Merge(r); err == nil || !strings.Contains(err.Error(), "itself") {
		t.Fatalf("merging a router into itself: %v", err)
	}
	if err := r.Merge(nil); err == nil {
		t.Fatal("merging a nil router returned no error")
	}
}

func TestGuardRejectionFreesSubscriptionSlot(t *testing.T) {
	r := trpcgo.NewRouter(trpcgo.WithSSEMaxConnections(1))
	trpcgo.MustVoidSubscribe(r, "events", func(ctx context.Context) (<-chan string, error) {
		ch := make(chan string)
		close(ch)
		return ch, nil
	}, trpcgo.UseGuard(requireGuardUser))
	h := trpc.NewHandler(r, "/trpc")
	for range 2 {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/trpc/events", nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401: %s", rec.Code, rec.Body.String())
		}
	}
	if n := r.TrackSSEConnection(0); n != 0 {
		t.Fatalf("connection count = %d, want 0", n)
	}
}

func BenchmarkRawCallCachedMiddleware(b *testing.B) {
	r := trpcgo.NewRouter()
	for range 10 {
		r.Use(func(next trpcgo.HandlerFunc) trpcgo.HandlerFunc {
			return func(ctx context.Context, input any) (any, error) { return next(ctx, input) }
		})
	}
	trpcgo.MustVoidQuery(r, "ping", func(context.Context) (string, error) { return "pong", nil })
	r.BuildProcedureMap()
	ctx := trpcgo.WithResponseMetadata(trpcgo.WithProcedureMeta(context.Background(), trpcgo.ProcedureMeta{Path: "ping", Type: trpcgo.ProcedureQuery}))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := r.RawCall(ctx, "ping", nil); err != nil {
			b.Fatal(err)
		}
	}
}
