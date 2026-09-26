package trpcgo_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/befabri/trpcgo"
	"github.com/befabri/trpcgo/trpc"
)

// BenchmarkServeHTTP measures the full HTTP request path including the
// lock-free procedure lookup. Use httptest.NewRequest (no network) to
// keep overhead low, but note that JSON marshal and recorder allocation
// still dominate — this benchmark is best used for regression detection,
// not micro-level lock analysis.
func BenchmarkServeHTTP(b *testing.B) {
	for _, n := range []int{1, 10, 100} {
		b.Run(fmt.Sprintf("procs=%d", n), func(b *testing.B) {
			router := trpcgo.NewRouter(trpcgo.WithMethodOverride(true))
			for i := range n {
				path := fmt.Sprintf("proc.%d", i)
				trpcgo.VoidQuery(router, path, func(ctx context.Context) (string, error) {
					return "ok", nil
				})
			}

			handler := trpc.NewHandler(router, "/trpc")
			target := fmt.Sprintf("/trpc/proc.%d", n/2)

			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					req := httptest.NewRequest(http.MethodGet, target, nil)
					w := httptest.NewRecorder()
					handler.ServeHTTP(w, req)
					if w.Code != http.StatusOK {
						b.Fatalf("status = %d", w.Code)
					}
				}
			})
		})
	}
}

// BenchmarkServeHTTPNotFound measures the fast-reject path (procedure not
// found). This is the cheapest code path through ServeHTTP and the closest
// proxy for isolating lookup + error formatting cost.
func BenchmarkServeHTTPNotFound(b *testing.B) {
	router := trpcgo.NewRouter(trpcgo.WithMethodOverride(true))
	trpcgo.VoidQuery(router, "exists", func(ctx context.Context) (string, error) {
		return "ok", nil
	})
	handler := trpc.NewHandler(router, "/trpc")

	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			req := httptest.NewRequest(http.MethodGet, "/trpc/missing", nil)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Code != http.StatusNotFound {
				b.Fatalf("status = %d, want 404", w.Code)
			}
		}
	})
}

// BenchmarkCall measures the server-side Call path which still uses RWMutex
// on the Router's live procedure map (not the handler snapshot). This serves
// as a baseline for comparing the locked vs lock-free paths.
func BenchmarkCall(b *testing.B) {
	router := trpcgo.NewRouter()
	trpcgo.VoidQuery(router, "echo", func(ctx context.Context) (string, error) {
		return "ok", nil
	})
	_ = trpc.NewHandler(router, "/trpc") // pre-compute middleware chains

	ctx := b.Context()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_, err := trpcgo.Call[any, string](router, ctx, "echo", nil)
			if err != nil {
				b.Fatal(err)
			}
		}
	})
}

type benchItem struct {
	ID    string            `json:"id"`
	Tags  []string          `json:"tags"`
	Attrs map[string]string `json:"attrs"`
}

type benchInput struct {
	Name  string      `json:"name"`
	Items []benchItem `json:"items"`
}

// BenchmarkRawCallInput measures decoding a nested input, where strict input
// also checks every key.
func BenchmarkRawCallInput(b *testing.B) {
	var raw strings.Builder
	raw.WriteString(`{"name":"bench","items":[`)
	for i := range 50 {
		if i > 0 {
			raw.WriteByte(',')
		}
		fmt.Fprintf(&raw, `{"id":"item-%d","tags":["a","b","c"],"attrs":{"color":"red","size":"large"}}`, i)
	}
	raw.WriteString(`]}`)
	input := json.RawMessage(raw.String())
	for _, strict := range []bool{true, false} {
		b.Run(fmt.Sprintf("strict=%v", strict), func(b *testing.B) {
			router := trpcgo.NewRouter(trpcgo.WithStrictInput(strict))
			trpcgo.MustQuery(router, "items", func(ctx context.Context, in benchInput) (int, error) {
				return len(in.Items), nil
			})
			ctx := b.Context()
			b.ReportAllocs()
			for b.Loop() {
				if _, err := router.RawCall(ctx, "items", input); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
