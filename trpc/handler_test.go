package trpc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/befabri/trpcgo"
	"github.com/befabri/trpcgo/trpc"
)

type echoInput struct {
	Message string `json:"message"`
}

type echoOutput struct {
	Reply string `json:"reply"`
}

func setupRouter(t *testing.T) *trpcgo.Router {
	t.Helper()
	r := trpcgo.NewRouter()
	if err := trpcgo.Query(r, "echo", func(ctx context.Context, input echoInput) (echoOutput, error) {
		return echoOutput{Reply: "echo: " + input.Message}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := trpcgo.VoidQuery(r, "ping", func(ctx context.Context) (string, error) {
		return "pong", nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := trpcgo.Mutation(r, "greet", func(ctx context.Context, input echoInput) (echoOutput, error) {
		return echoOutput{Reply: "hello, " + input.Message}, nil
	}); err != nil {
		t.Fatal(err)
	}
	return r
}

func setupSubscriptionRouter(t *testing.T, called *bool) *trpcgo.Router {
	t.Helper()
	r := trpcgo.NewRouter()
	if err := trpcgo.VoidSubscribe(r, "events", func(ctx context.Context) (<-chan string, error) {
		if called != nil {
			*called = true
		}
		ch := make(chan string, 1)
		ch <- "hello"
		close(ch)
		return ch, nil
	}); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestHandler_QueryGET(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc")

	input, _ := json.Marshal(map[string]string{"message": "world"})
	req := httptest.NewRequest(http.MethodGet, "/trpc/echo?input="+string(input), nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var env struct {
		Result struct {
			Data echoOutput `json:"data"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("failed to unmarshal: %v\nbody: %s", err, rec.Body.String())
	}
	if env.Result.Data.Reply != "echo: world" {
		t.Fatalf("expected 'echo: world', got %q", env.Result.Data.Reply)
	}
}

func TestHandler_MutationPOST(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc")

	body, _ := json.Marshal(map[string]string{"message": "alice"})
	req := httptest.NewRequest(http.MethodPost, "/trpc/greet", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var env struct {
		Result struct {
			Data echoOutput `json:"data"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Result.Data.Reply != "hello, alice" {
		t.Fatalf("expected 'hello, alice', got %q", env.Result.Data.Reply)
	}
}

func TestHandler_NotFound(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc")

	req := httptest.NewRequest(http.MethodGet, "/trpc/nonexistent", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}
}

func TestHandler_MethodNotAllowed(t *testing.T) {
	called := false
	r := trpcgo.NewRouter()
	if err := trpcgo.Query(r, "echo", func(ctx context.Context, input echoInput) (echoOutput, error) {
		called = true
		return echoOutput{Reply: "echo: " + input.Message}, nil
	}); err != nil {
		t.Fatal(err)
	}
	h := trpc.NewHandler(r, "/trpc")

	req := httptest.NewRequest(http.MethodPut, "/trpc/echo", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rec.Code)
	}
	if called {
		t.Fatal("handler should not execute a procedure after rejecting an unsupported HTTP method")
	}
}

func TestHandler_QueryPostNotAllowed(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc")

	body, _ := json.Marshal(map[string]string{"message": "test"})
	req := httptest.NewRequest(http.MethodPost, "/trpc/echo", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 (queries use GET), got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandler_QueryPostWithMethodOverride(t *testing.T) {
	r := trpcgo.NewRouter(trpcgo.WithMethodOverride(true))
	if err := trpcgo.Query(r, "echo", func(ctx context.Context, input echoInput) (echoOutput, error) {
		return echoOutput{Reply: "echo: " + input.Message}, nil
	}); err != nil {
		t.Fatal(err)
	}
	h := trpc.NewHandler(r, "/trpc")

	body, _ := json.Marshal(map[string]string{"message": "override"})
	req := httptest.NewRequest(http.MethodPost, "/trpc/echo", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with method override, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandler_PostRequiresJSONContentType(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc")

	req := httptest.NewRequest(http.MethodPost, "/trpc/greet", strings.NewReader(`{"message":"alice"}`))
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("status = %d, want 415: %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/trpc/greet", strings.NewReader(`{"message":"alice"}`))
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for charset content type: %s", rec.Code, rec.Body.String())
	}
}

func TestHandler_PostWithoutBodyAllowsMissingContentType(t *testing.T) {
	r := trpcgo.NewRouter()
	if err := trpcgo.VoidMutation(r, "ping", func(ctx context.Context) (string, error) {
		return "pong", nil
	}); err != nil {
		t.Fatal(err)
	}
	h := trpc.NewHandler(r, "/trpc")

	req := httptest.NewRequest(http.MethodPost, "/trpc/ping", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for empty body without content type: %s", rec.Code, rec.Body.String())
	}
}

func TestHandler_CSRFRejectsCrossOriginPost(t *testing.T) {
	called := false
	r := trpcgo.NewRouter()
	if err := trpcgo.Mutation(r, "greet", func(ctx context.Context, input echoInput) (echoOutput, error) {
		called = true
		return echoOutput{Reply: "hello, " + input.Message}, nil
	}); err != nil {
		t.Fatal(err)
	}
	h := trpc.NewHandler(r, "/trpc")

	req := httptest.NewRequest(http.MethodPost, "https://api.example.test/trpc/greet", strings.NewReader(`{"message":"alice"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if called {
		t.Fatal("handler should not run for cross-origin POST")
	}
}

func TestHandler_CSRFAllowsSameOriginPost(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc")

	req := httptest.NewRequest(http.MethodPost, "https://api.example.test/trpc/greet", strings.NewReader(`{"message":"alice"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://api.example.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for same-origin POST: %s", rec.Code, rec.Body.String())
	}
}

func TestHandler_CSRFAllowsSameOriginWithDefaultPort(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc")

	req := httptest.NewRequest(http.MethodPost, "https://api.example.test:443/trpc/greet", strings.NewReader(`{"message":"alice"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://api.example.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for same-origin POST with default port: %s", rec.Code, rec.Body.String())
	}
}

func TestHandler_CSRFRejectsInvalidRequestHost(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc")

	req := httptest.NewRequest(http.MethodPost, "http://api.example.test/trpc/greet", strings.NewReader(`{"message":"alice"}`))
	req.Host = "api.example.test:bad"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://api.example.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 for invalid request host: %s", rec.Code, rec.Body.String())
	}
}

func TestHandler_CSRFAllowsSameOriginRefererWithPath(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc")

	req := httptest.NewRequest(http.MethodPost, "https://api.example.test/trpc/greet", strings.NewReader(`{"message":"alice"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Referer", "https://api.example.test/dashboard?tab=users")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for same-origin referer with path: %s", rec.Code, rec.Body.String())
	}
}

func TestHandler_CSRFRejectsOriginHeaderWithPath(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc")

	req := httptest.NewRequest(http.MethodPost, "https://api.example.test/trpc/greet", strings.NewReader(`{"message":"alice"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://api.example.test/dashboard")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 for Origin header with path: %s", rec.Code, rec.Body.String())
	}
}

func TestHandler_CSRFRejectsRefererWithUserinfo(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc")

	req := httptest.NewRequest(http.MethodPost, "https://api.example.test/trpc/greet", strings.NewReader(`{"message":"alice"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Referer", "https://user@api.example.test/dashboard")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 for referer with userinfo: %s", rec.Code, rec.Body.String())
	}
}

func TestHandler_CSRFPublicOriginAllowsTLSProxySameOriginPost(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc", trpc.WithPublicOrigin("https://api.example.test"))

	req := httptest.NewRequest(http.MethodPost, "http://api.example.test/trpc/greet", strings.NewReader(`{"message":"alice"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://api.example.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for configured public origin behind TLS proxy: %s", rec.Code, rec.Body.String())
	}
}

func TestHandler_CSRFPublicOriginRejectsPathConfiguration(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc", trpc.WithPublicOrigin("https://api.example.test/app"))

	req := httptest.NewRequest(http.MethodPost, "http://api.example.test/trpc/greet", strings.NewReader(`{"message":"alice"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://api.example.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 for public origin configured with path: %s", rec.Code, rec.Body.String())
	}
}

func TestHandler_TrustedOriginCanonicalizesDefaultPort(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc", trpc.WithTrustedOrigins("https://app.example.test:443"))

	req := httptest.NewRequest(http.MethodPost, "https://api.example.test/trpc/greet", strings.NewReader(`{"message":"alice"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://app.example.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for trusted origin with default port: %s", rec.Code, rec.Body.String())
	}
}

func TestHandler_CSRFRejectsCookiePostWithoutOriginOrReferer(t *testing.T) {
	called := false
	r := trpcgo.NewRouter()
	if err := trpcgo.Mutation(r, "greet", func(ctx context.Context, input echoInput) (echoOutput, error) {
		called = true
		return echoOutput{Reply: "hello, " + input.Message}, nil
	}); err != nil {
		t.Fatal(err)
	}
	h := trpc.NewHandler(r, "/trpc")

	req := httptest.NewRequest(http.MethodPost, "/trpc/greet", strings.NewReader(`{"message":"alice"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", "sid=123")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if called {
		t.Fatal("handler should not run for cookie POST without Origin or Referer")
	}
}

func TestHandler_CSRFRequireOriginRejectsPostWithoutOriginOrReferer(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc", trpc.WithCSRFRequireOrigin(true))

	req := httptest.NewRequest(http.MethodPost, "/trpc/greet", strings.NewReader(`{"message":"alice"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
}

func TestHandler_SubscriptionOriginCheckDisabledByDefault(t *testing.T) {
	called := false
	r := setupSubscriptionRouter(t, &called)
	h := trpc.NewHandler(r, "/trpc")

	req := httptest.NewRequest(http.MethodGet, "https://api.example.test/trpc/events", nil)
	req.Header.Set("Origin", "https://evil.example.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 when subscription origin check is disabled: %s", rec.Code, rec.Body.String())
	}
	if !called {
		t.Fatal("subscription should run when origin check is disabled")
	}
}

func TestHandler_SubscriptionOriginCheckRejectsCrossOriginGet(t *testing.T) {
	called := false
	r := setupSubscriptionRouter(t, &called)
	h := trpc.NewHandler(r, "/trpc", trpc.WithSubscriptionOriginCheck(true))

	req := httptest.NewRequest(http.MethodGet, "https://api.example.test/trpc/events", nil)
	req.Header.Set("Origin", "https://evil.example.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if called {
		t.Fatal("subscription should not run for rejected cross-origin GET")
	}
}

func TestHandler_SubscriptionOriginCheckRejectsCookieGetWithoutOriginOrReferer(t *testing.T) {
	called := false
	r := setupSubscriptionRouter(t, &called)
	h := trpc.NewHandler(r, "/trpc", trpc.WithSubscriptionOriginCheck(true))

	req := httptest.NewRequest(http.MethodGet, "https://api.example.test/trpc/events", nil)
	req.Header.Set("Cookie", "sid=123")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if called {
		t.Fatal("subscription should not run for cookie GET without Origin or Referer")
	}
}

func TestHandler_SubscriptionOriginCheckAllowsNonCookieGetWithoutOriginOrReferer(t *testing.T) {
	called := false
	r := setupSubscriptionRouter(t, &called)
	h := trpc.NewHandler(r, "/trpc", trpc.WithSubscriptionOriginCheck(true))

	req := httptest.NewRequest(http.MethodGet, "https://api.example.test/trpc/events", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for non-cookie subscription without browser origin headers: %s", rec.Code, rec.Body.String())
	}
	if !called {
		t.Fatal("subscription should run for non-cookie GET without Origin or Referer")
	}
}

func TestHandler_SubscriptionOriginCheckAllowsSameOriginGet(t *testing.T) {
	called := false
	r := setupSubscriptionRouter(t, &called)
	h := trpc.NewHandler(r, "/trpc", trpc.WithSubscriptionOriginCheck(true))

	req := httptest.NewRequest(http.MethodGet, "https://api.example.test/trpc/events", nil)
	req.Header.Set("Origin", "https://api.example.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for same-origin subscription: %s", rec.Code, rec.Body.String())
	}
	if !called {
		t.Fatal("subscription should run for same-origin GET")
	}
}

func TestHandler_SubscriptionOriginCheckAllowsCORSOrigin(t *testing.T) {
	called := false
	r := setupSubscriptionRouter(t, &called)
	h := trpc.NewHandler(r, "/trpc",
		trpc.WithCORS(trpc.CORSConfig{
			AllowedOrigins:   []string{"https://app.example.test"},
			AllowCredentials: true,
		}),
		trpc.WithSubscriptionOriginCheck(true),
	)

	req := httptest.NewRequest(http.MethodGet, "https://api.example.test/trpc/events", nil)
	req.Header.Set("Origin", "https://app.example.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for CORS-allowed subscription: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example.test" {
		t.Fatalf("Access-Control-Allow-Origin = %q", got)
	}
	if !called {
		t.Fatal("subscription should run for CORS-allowed origin")
	}
}

func TestHandler_SubscriptionOriginCheckAllowsTrustedOriginWithoutCORS(t *testing.T) {
	// External CORS middleware case: no trpc.WithCORS, but the origin is
	// explicitly trusted. The subscription check must honor WithTrustedOrigins.
	called := false
	r := setupSubscriptionRouter(t, &called)
	h := trpc.NewHandler(r, "/trpc",
		trpc.WithTrustedOrigins("https://app.example.test"),
		trpc.WithSubscriptionOriginCheck(true),
	)

	req := httptest.NewRequest(http.MethodGet, "https://api.example.test/trpc/events", nil)
	req.Header.Set("Origin", "https://app.example.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for trusted-origin subscription: %s", rec.Code, rec.Body.String())
	}
	if !called {
		t.Fatal("subscription should run for trusted origin")
	}
}

func TestHandler_SubscriptionOriginCheckAllowsSameOriginRefererWithPath(t *testing.T) {
	called := false
	r := setupSubscriptionRouter(t, &called)
	h := trpc.NewHandler(r, "/trpc", trpc.WithSubscriptionOriginCheck(true))

	req := httptest.NewRequest(http.MethodGet, "https://api.example.test/trpc/events", nil)
	req.Header.Set("Referer", "https://api.example.test/dashboard?tab=live")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for same-origin referer: %s", rec.Code, rec.Body.String())
	}
	if !called {
		t.Fatal("subscription should run for same-origin referer")
	}
}

func TestHandler_SubscriptionOriginCheckRejectsCrossOriginReferer(t *testing.T) {
	called := false
	r := setupSubscriptionRouter(t, &called)
	h := trpc.NewHandler(r, "/trpc", trpc.WithSubscriptionOriginCheck(true))

	req := httptest.NewRequest(http.MethodGet, "https://api.example.test/trpc/events", nil)
	req.Header.Set("Referer", "https://evil.example.test/page")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 for cross-origin referer: %s", rec.Code, rec.Body.String())
	}
	if called {
		t.Fatal("subscription should not run for cross-origin referer")
	}
}

func TestHandler_SubscriptionOriginCheckAllowsPublicOriginProxy(t *testing.T) {
	// TLS-terminating proxy: the server sees internal http while the browser
	// uses the public https origin.
	called := false
	r := setupSubscriptionRouter(t, &called)
	h := trpc.NewHandler(r, "/trpc",
		trpc.WithPublicOrigin("https://api.example.test"),
		trpc.WithSubscriptionOriginCheck(true),
	)

	req := httptest.NewRequest(http.MethodGet, "http://api.example.test/trpc/events", nil)
	req.Header.Set("Origin", "https://api.example.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for configured public origin: %s", rec.Code, rec.Body.String())
	}
	if !called {
		t.Fatal("subscription should run for public origin behind TLS proxy")
	}
}

func TestHandler_SubscriptionOriginCheckPostRequiresCSRFTrust(t *testing.T) {
	// POST subscriptions pass through the POST CSRF check first, which honors
	// trusted origins but not CORS read access. A CORS-allowed but untrusted
	// origin is therefore rejected before the subscription check runs.
	called := false
	r := setupSubscriptionRouter(t, &called)
	h := trpc.NewHandler(r, "/trpc",
		trpc.WithCORS(trpc.CORSConfig{AllowedOrigins: []string{"https://app.example.test"}}),
		trpc.WithSubscriptionOriginCheck(true),
	)

	req := httptest.NewRequest(http.MethodPost, "https://api.example.test/trpc/events", nil)
	req.Header.Set("Origin", "https://app.example.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 for cross-origin POST subscription without trust: %s", rec.Code, rec.Body.String())
	}
	if called {
		t.Fatal("POST subscription should not run for untrusted cross-origin request")
	}
}

func TestHandler_SubscriptionOriginCheckWildcardRejectsCookieRequest(t *testing.T) {
	// Wildcard CORS must not let a cookie-bearing cross-site subscription reach
	// the resolver, even though the browser would block the response read.
	called := false
	r := setupSubscriptionRouter(t, &called)
	h := trpc.NewHandler(r, "/trpc",
		trpc.WithCORS(trpc.CORSConfig{AllowedOrigins: []string{"*"}}),
		trpc.WithSubscriptionOriginCheck(true),
	)

	req := httptest.NewRequest(http.MethodGet, "https://api.example.test/trpc/events", nil)
	req.Header.Set("Origin", "https://evil.example.test")
	req.Header.Set("Cookie", "sid=123")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 for wildcard CORS cookie subscription: %s", rec.Code, rec.Body.String())
	}
	if called {
		t.Fatal("subscription should not run for cookie-bearing cross-site request under wildcard CORS")
	}
}

func TestHandler_SubscriptionOriginCheckWildcardAllowsCookielessRequest(t *testing.T) {
	// Without a cookie there is no ambient credential, so wildcard CORS may
	// still admit an anonymous cross-site subscription.
	called := false
	r := setupSubscriptionRouter(t, &called)
	h := trpc.NewHandler(r, "/trpc",
		trpc.WithCORS(trpc.CORSConfig{AllowedOrigins: []string{"*"}}),
		trpc.WithSubscriptionOriginCheck(true),
	)

	req := httptest.NewRequest(http.MethodGet, "https://api.example.test/trpc/events", nil)
	req.Header.Set("Origin", "https://other.example.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for cookie-less wildcard subscription: %s", rec.Code, rec.Body.String())
	}
	if !called {
		t.Fatal("cookie-less wildcard subscription should run")
	}
}

func TestHandler_CORSPreflight(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc", trpc.WithCORS(trpc.CORSConfig{
		AllowedOrigins:   []string{"https://app.example.test:443"},
		AllowCredentials: true,
	}))

	req := httptest.NewRequest(http.MethodOptions, "/trpc/greet", nil)
	req.Header.Set("Origin", "https://app.example.test:443")
	req.Header.Set("Access-Control-Request-Method", "POST")
	req.Header.Set("Access-Control-Request-Headers", "Content-Type, Authorization")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example.test:443" {
		t.Fatalf("Access-Control-Allow-Origin = %q", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Fatalf("Access-Control-Allow-Credentials = %q", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Methods"); !strings.Contains(got, "POST") {
		t.Fatalf("Access-Control-Allow-Methods = %q", got)
	}
	if vary := rec.Header().Get("Vary"); !strings.Contains(vary, "Origin") || !strings.Contains(vary, "Access-Control-Request-Method") {
		t.Fatalf("Vary = %q", vary)
	}
}

func TestHandler_CORSMaxAge(t *testing.T) {
	preflight := func(t *testing.T, h *trpc.Handler) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodOptions, "/trpc/greet", nil)
		req.Header.Set("Origin", "https://app.example.test")
		req.Header.Set("Access-Control-Request-Method", "POST")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204: %s", rec.Code, rec.Body.String())
		}
		return rec.Header().Get("Access-Control-Max-Age")
	}

	t.Run("whole seconds emitted verbatim", func(t *testing.T) {
		r := setupRouter(t)
		h := trpc.NewHandler(r, "/trpc", trpc.WithCORS(trpc.CORSConfig{
			AllowedOrigins: []string{"https://app.example.test"},
			MaxAge:         600 * time.Second,
		}))
		if got := preflight(t, h); got != "600" {
			t.Fatalf("Access-Control-Max-Age = %q, want %q", got, "600")
		}
	})

	t.Run("positive sub-second is not truncated to zero", func(t *testing.T) {
		r := setupRouter(t)
		h := trpc.NewHandler(r, "/trpc", trpc.WithCORS(trpc.CORSConfig{
			AllowedOrigins: []string{"https://app.example.test"},
			MaxAge:         500 * time.Millisecond,
		}))
		// The caller asked for caching; 0 would mean "do not cache" — round up to 1s.
		if got := preflight(t, h); got != "1" {
			t.Fatalf("Access-Control-Max-Age = %q, want %q (sub-second must not become 0)", got, "1")
		}
	})

	t.Run("zero MaxAge omits the header", func(t *testing.T) {
		r := setupRouter(t)
		h := trpc.NewHandler(r, "/trpc", trpc.WithCORS(trpc.CORSConfig{
			AllowedOrigins: []string{"https://app.example.test"},
		}))
		if got := preflight(t, h); got != "" {
			t.Fatalf("Access-Control-Max-Age = %q, want empty when MaxAge unset", got)
		}
	})
}

func TestHandler_CORSRejectsDisallowedPreflightOrigin(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc", trpc.WithCORS(trpc.CORSConfig{
		AllowedOrigins: []string{"https://app.example.test"},
	}))

	req := httptest.NewRequest(http.MethodOptions, "/trpc/greet", nil)
	req.Header.Set("Origin", "https://evil.example.test")
	req.Header.Set("Access-Control-Request-Method", "POST")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("disallowed origin got Access-Control-Allow-Origin = %q", got)
	}
	if vary := rec.Header().Get("Vary"); !strings.Contains(vary, "Origin") {
		t.Fatalf("Vary = %q, want Origin for disallowed preflight", vary)
	}
}

func TestHandler_CORSAllowedOriginDoesNotBypassCSRF(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc", trpc.WithCORS(trpc.CORSConfig{
		AllowedOrigins:   []string{"https://app.example.test"},
		AllowCredentials: true,
	}))

	req := httptest.NewRequest(http.MethodPost, "https://api.example.test/trpc/greet", strings.NewReader(`{"message":"alice"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://app.example.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 because CORS does not grant CSRF trust: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example.test" {
		t.Fatalf("Access-Control-Allow-Origin = %q", got)
	}
}

func TestHandler_CORSWithTrustedOriginAllowsCSRF(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc",
		trpc.WithCORS(trpc.CORSConfig{
			AllowedOrigins:   []string{"https://app.example.test"},
			AllowCredentials: true,
		}),
		trpc.WithTrustedOrigins("https://app.example.test"),
	)

	req := httptest.NewRequest(http.MethodPost, "https://api.example.test/trpc/greet", strings.NewReader(`{"message":"alice"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://app.example.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for explicitly trusted CORS origin: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example.test" {
		t.Fatalf("Access-Control-Allow-Origin = %q", got)
	}
}

func TestHandler_TrustedOriginRejectsNonOriginConfiguration(t *testing.T) {
	tests := []string{
		"https://app.example.test/",
		"https://app.example.test/admin",
		"https://app.example.test?debug=true",
		"https://app.example.test#section",
		"https://user@app.example.test",
		"https://app.example.test:bad",
	}

	for _, configuredOrigin := range tests {
		t.Run(configuredOrigin, func(t *testing.T) {
			r := setupRouter(t)
			h := trpc.NewHandler(r, "/trpc", trpc.WithTrustedOrigins(configuredOrigin))

			req := httptest.NewRequest(http.MethodPost, "https://api.example.test/trpc/greet", strings.NewReader(`{"message":"alice"}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", "https://app.example.test")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403 for trusted origin configured as %q: %s", rec.Code, configuredOrigin, rec.Body.String())
			}
		})
	}
}

func TestHandler_CORSRejectsPathConfiguredOrigin(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc", trpc.WithCORS(trpc.CORSConfig{
		AllowedOrigins: []string{"https://app.example.test/admin"},
	}))

	req := httptest.NewRequest(http.MethodOptions, "/trpc/greet", nil)
	req.Header.Set("Origin", "https://app.example.test")
	req.Header.Set("Access-Control-Request-Method", "POST")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 for CORS origin configured with path", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("Access-Control-Allow-Origin = %q, want empty", got)
	}
}

func TestHandler_BatchGET(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc")

	input, _ := json.Marshal(map[string]json.RawMessage{
		"0": json.RawMessage(`{"message":"a"}`),
		"1": json.RawMessage(`{"message":"b"}`),
	})
	req := httptest.NewRequest(http.MethodGet, "/trpc/echo,echo?batch=1&input="+string(input), nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var results []json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &results); err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
}

func TestHandler_BatchMaxSizeBoundaries(t *testing.T) {
	t.Run("exact limit allowed", func(t *testing.T) {
		called := 0
		r := trpcgo.NewRouter(trpcgo.WithMaxBatchSize(2))
		if err := trpcgo.VoidQuery(r, "ping", func(ctx context.Context) (string, error) {
			called++
			return "pong", nil
		}); err != nil {
			t.Fatal(err)
		}
		h := trpc.NewHandler(r, "/trpc")

		req := httptest.NewRequest(http.MethodGet, "/trpc/ping,ping?batch=1", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 at batch limit: %s", rec.Code, rec.Body.String())
		}
		if called != 2 {
			t.Fatalf("called = %d, want 2", called)
		}
	})

	t.Run("exceeding limit rejected", func(t *testing.T) {
		called := 0
		r := trpcgo.NewRouter(trpcgo.WithMaxBatchSize(1))
		if err := trpcgo.VoidQuery(r, "ping", func(ctx context.Context) (string, error) {
			called++
			return "pong", nil
		}); err != nil {
			t.Fatal(err)
		}
		h := trpc.NewHandler(r, "/trpc")

		req := httptest.NewRequest(http.MethodGet, "/trpc/ping,ping?batch=1", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 above batch limit: %s", rec.Code, rec.Body.String())
		}
		if called != 0 {
			t.Fatalf("called = %d, want 0 after batch limit rejection", called)
		}
	})

	t.Run("unlimited allows batch", func(t *testing.T) {
		called := 0
		r := trpcgo.NewRouter(trpcgo.WithMaxBatchSize(-1))
		if err := trpcgo.VoidQuery(r, "ping", func(ctx context.Context) (string, error) {
			called++
			return "pong", nil
		}); err != nil {
			t.Fatal(err)
		}
		h := trpc.NewHandler(r, "/trpc")

		req := httptest.NewRequest(http.MethodGet, "/trpc/ping,ping?batch=1", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 with unlimited batch size: %s", rec.Code, rec.Body.String())
		}
		if called != 2 {
			t.Fatalf("called = %d, want 2", called)
		}
	})
}

func TestHandler_BatchRejectsSubscriptionsBeforeExecute(t *testing.T) {
	called := false
	r := trpcgo.NewRouter()
	if err := trpcgo.VoidSubscribe(r, "events", func(ctx context.Context) (<-chan string, error) {
		called = true
		ch := make(chan string)
		close(ch)
		return ch, nil
	}); err != nil {
		t.Fatal(err)
	}
	h := trpc.NewHandler(r, "/trpc")

	req := httptest.NewRequest(http.MethodGet, "/trpc/events,events?batch=1", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for batched subscription: %s", rec.Code, rec.Body.String())
	}
	if called {
		t.Fatal("subscription should not execute after batched subscription rejection")
	}
}

func TestHandler_JSONLBatchGET(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc")

	input, _ := json.Marshal(map[string]json.RawMessage{
		"1": json.RawMessage(`{"message":"jsonl"}`),
	})
	req := httptest.NewRequest(http.MethodGet, "/trpc/ping,echo?batch=1&input="+url.QueryEscape(string(input)), nil)
	req.Header.Set("trpc-accept", "application/jsonl")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	if vary := rec.Header().Get("Vary"); vary != "trpc-accept" {
		t.Fatalf("Vary = %q, want trpc-accept", vary)
	}

	lines := strings.Split(strings.TrimSpace(rec.Body.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d JSONL lines, want 3:\n%s", len(lines), rec.Body.String())
	}
	if !strings.Contains(lines[0], `"0"`) || !strings.Contains(lines[0], `"1"`) {
		t.Fatalf("head line missing batch indexes: %s", lines[0])
	}
	var head map[string][][]any
	if err := json.Unmarshal([]byte(lines[0]), &head); err != nil {
		t.Fatalf("failed to unmarshal JSONL head: %v\n%s", err, lines[0])
	}
	for i := range 2 {
		key := string(rune('0' + i))
		entry := head[key]
		if len(entry) != 2 || len(entry[0]) != 1 || len(entry[1]) != 3 {
			t.Fatalf("head[%q] has unexpected shape: %#v", key, entry)
		}
		if entry[0][0] != float64(0) || entry[1][1] != float64(0) || entry[1][2] != float64(i) {
			t.Fatalf("head[%q] = %#v, want [[0],[nil,0,%d]]", key, entry, i)
		}
	}
	seenChunks := make(map[int]bool)
	for _, line := range lines[1:] {
		var chunk []any
		if err := json.Unmarshal([]byte(line), &chunk); err != nil {
			t.Fatalf("failed to unmarshal JSONL chunk: %v\n%s", err, line)
		}
		if len(chunk) != 3 {
			t.Fatalf("chunk has unexpected shape: %#v", chunk)
		}
		idx, ok := chunk[0].(float64)
		if !ok {
			t.Fatalf("chunk index has type %T, want number", chunk[0])
		}
		if chunk[1] != float64(0) {
			t.Fatalf("chunk control value = %#v, want 0 in %#v", chunk[1], chunk)
		}
		seenChunks[int(idx)] = true
	}
	if !seenChunks[0] || !seenChunks[1] {
		t.Fatalf("JSONL chunks missing indexes 0 and 1: %#v", seenChunks)
	}
	if !strings.Contains(rec.Body.String(), `"pong"`) {
		t.Fatalf("JSONL body missing ping result: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"echo: jsonl"`) {
		t.Fatalf("JSONL body missing echo result: %s", rec.Body.String())
	}
}

type noFlushResponseWriter struct {
	header http.Header
	status int
	body   strings.Builder
}

func (w *noFlushResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *noFlushResponseWriter) Write(b []byte) (int, error) {
	return w.body.Write(b)
}

func (w *noFlushResponseWriter) WriteHeader(status int) {
	w.status = status
}

func TestHandler_JSONLBatchRequiresFlusher(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc")
	req := httptest.NewRequest(http.MethodGet, "/trpc/ping,ping?batch=1", nil)
	req.Header.Set("trpc-accept", "application/jsonl")
	rec := &noFlushResponseWriter{}

	h.ServeHTTP(rec, req)

	if rec.status != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body: %s", rec.status, rec.body.String())
	}
	if !strings.Contains(rec.body.String(), "streaming not supported") {
		t.Fatalf("body missing streaming error: %s", rec.body.String())
	}
}

func TestHandler_Subscription(t *testing.T) {
	r := trpcgo.NewRouter()
	if err := trpcgo.VoidSubscribe(r, "counter", func(ctx context.Context) (<-chan int, error) {
		ch := make(chan int, 3)
		ch <- 1
		ch <- 2
		ch <- 3
		close(ch)
		return ch, nil
	}); err != nil {
		t.Fatal(err)
	}

	h := trpc.NewHandler(r, "/trpc")
	req := httptest.NewRequest(http.MethodGet, "/trpc/counter", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("expected text/event-stream, got %q", ct)
	}

	body := rec.Body.String()

	// tRPC SSE starts with "connected" event.
	if !strings.Contains(body, "event: connected\n") {
		t.Fatalf("expected connected event in: %s", body)
	}

	// Should contain 3 data messages and a return event.
	dataCount := strings.Count(body, "\ndata: ")
	// data lines: 1 for connected + 3 for items + 1 for return = at least 5
	if dataCount < 4 {
		t.Fatalf("expected at least 4 data lines, got %d in: %s", dataCount, body)
	}
	if !strings.Contains(body, "event: return\n") {
		t.Fatalf("expected return event in: %s", body)
	}
}

func TestHandler_LastEventIDMergedOnlyForSubscriptions(t *testing.T) {
	t.Run("subscription receives last event id", func(t *testing.T) {
		type subInput struct {
			LastEventID string `json:"lastEventId"`
		}
		gotID := make(chan string, 1)
		r := trpcgo.NewRouter()
		if err := trpcgo.Subscribe(r, "events", func(ctx context.Context, input subInput) (<-chan string, error) {
			gotID <- input.LastEventID
			ch := make(chan string)
			close(ch)
			return ch, nil
		}); err != nil {
			t.Fatal(err)
		}
		h := trpc.NewHandler(r, "/trpc")

		req := httptest.NewRequest(http.MethodGet, "/trpc/events", nil)
		req.Header.Set("Last-Event-Id", "evt-1")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		select {
		case id := <-gotID:
			if id != "evt-1" {
				t.Fatalf("lastEventId = %q, want evt-1", id)
			}
		default:
			t.Fatal("subscription handler did not receive input")
		}
	})

	t.Run("query ignores last event id", func(t *testing.T) {
		called := false
		r := trpcgo.NewRouter()
		if err := trpcgo.Query(r, "echo", func(ctx context.Context, input echoInput) (echoOutput, error) {
			called = true
			return echoOutput{Reply: "echo: " + input.Message}, nil
		}); err != nil {
			t.Fatal(err)
		}
		h := trpc.NewHandler(r, "/trpc")
		input, _ := json.Marshal(map[string]string{"message": "world"})

		req := httptest.NewRequest(http.MethodGet, "/trpc/echo?input="+url.QueryEscape(string(input)), nil)
		req.Header.Set("Last-Event-Id", "evt-ignored")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 when query has Last-Event-Id: %s", rec.Code, rec.Body.String())
		}
		if !called {
			t.Fatal("query did not execute")
		}
	})
}

// The header is not part of the body MaxBodySize already bounds, so the
// input it is merged into is checked again.
func TestHandler_LastEventIDCountsTowardMaxBodySize(t *testing.T) {
	type subInput struct {
		LastEventID string `json:"lastEventId"`
	}
	called := false
	r := trpcgo.NewRouter(trpcgo.WithMaxBodySize(64))
	if err := trpcgo.Subscribe(r, "events", func(ctx context.Context, input subInput) (<-chan string, error) {
		called = true
		ch := make(chan string)
		close(ch)
		return ch, nil
	}); err != nil {
		t.Fatal(err)
	}
	h := trpc.NewHandler(r, "/trpc")

	for id, want := range map[string]int{
		strings.Repeat("x", 40): http.StatusOK,
		strings.Repeat("x", 60): http.StatusRequestEntityTooLarge,
	} {
		called = false
		req := httptest.NewRequest(http.MethodGet, "/trpc/events?input="+url.QueryEscape(`{"lastEventId":"old"}`), nil)
		req.Header.Set("Last-Event-Id", id)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want || called != (want == http.StatusOK) {
			t.Fatalf("%d-byte event ID: status = %d, resolver called = %v, want %d: %s", len(id), rec.Code, called, want, rec.Body.String())
		}
	}
}

// Guards admit a subscription before anything of its input is read, the
// event ID included.
func TestHandler_SSEGuardsRunBeforeLastEventID(t *testing.T) {
	type subInput struct {
		LastEventID string `json:"lastEventId"`
	}
	r := trpcgo.NewRouter(trpcgo.WithMaxBodySize(64))
	if err := trpcgo.Subscribe(r, "events", func(ctx context.Context, input subInput) (<-chan string, error) {
		t.Error("resolver ran")
		return nil, nil
	}, trpcgo.UseGuard(func(context.Context) (context.Context, error) {
		return nil, trpcgo.NewError(trpcgo.CodeUnauthorized, "login required")
	})); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/trpc/events", nil)
	req.Header.Set("Last-Event-Id", strings.Repeat("x", 100))
	rec := httptest.NewRecorder()
	trpc.NewHandler(r, "/trpc").ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 before the event ID is measured: %s", rec.Code, rec.Body.String())
	}
}

// A void subscription never reads its input, so the event ID is not merged
// into it and does not count toward MaxBodySize.
func TestHandler_LastEventIDIgnoredForVoidSubscriptions(t *testing.T) {
	r := trpcgo.NewRouter(trpcgo.WithMaxBodySize(64))
	if err := trpcgo.VoidSubscribe(r, "events", func(ctx context.Context) (<-chan string, error) {
		ch := make(chan string)
		close(ch)
		return ch, nil
	}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/trpc/events", nil)
	req.Header.Set("Last-Event-Id", strings.Repeat("x", 100))
	rec := httptest.NewRecorder()
	trpc.NewHandler(r, "/trpc").ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestHandler_SSEUnlimitedMaxDurationWaitsForData(t *testing.T) {
	r := trpcgo.NewRouter(trpcgo.WithSSEMaxDuration(-1))
	if err := trpcgo.VoidSubscribe(r, "late", func(ctx context.Context) (<-chan string, error) {
		ch := make(chan string, 1)
		go func() {
			time.Sleep(10 * time.Millisecond)
			ch <- "late"
			close(ch)
		}()
		return ch, nil
	}); err != nil {
		t.Fatal(err)
	}
	h := trpc.NewHandler(r, "/trpc")
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/trpc/late", nil).WithContext(ctx)
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `data: "late"`) {
		t.Fatalf("SSE body missing delayed item with unlimited max duration: %s", rec.Body.String())
	}
}

func TestHandler_SSEOneNanosecondMaxDurationReturns(t *testing.T) {
	r := trpcgo.NewRouter(
		trpcgo.WithSSEMaxDuration(time.Nanosecond),
		trpcgo.WithSSEPingInterval(time.Hour),
	)
	ctxDone := make(chan struct{})
	if err := trpcgo.VoidSubscribe(r, "never", func(ctx context.Context) (<-chan string, error) {
		context.AfterFunc(ctx, func() { close(ctxDone) })
		return make(chan string), nil
	}); err != nil {
		t.Fatal(err)
	}
	h := trpc.NewHandler(r, "/trpc")
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/trpc/never", nil).WithContext(ctx)
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "event: return\n") {
		t.Fatalf("SSE body missing max-duration return event: %s", rec.Body.String())
	}
	select {
	case <-ctxDone:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("subscription context was not canceled after max duration")
	}
}

func TestHandler_SSEStreamPanicWritesSerializedError(t *testing.T) {
	r := trpcgo.NewRouter(trpcgo.WithSSEMaxDuration(10 * time.Millisecond))
	if err := trpcgo.VoidSubscribe(r, "panic", func(ctx context.Context) (<-chan string, error) {
		ch := make(chan string, 1)
		ch <- "boom"
		return ch, nil
	}, trpcgo.WithOutputValidator(func(any) error {
		panic("validator panic")
	})); err != nil {
		t.Fatal(err)
	}
	h := trpc.NewHandler(r, "/trpc")
	req := httptest.NewRequest(http.MethodGet, "/trpc/panic", nil)
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "event: serialized-error\n") {
		t.Fatalf("SSE body missing serialized error after stream panic: %s", rec.Body.String())
	}
}

func TestHandler_SSEConnectionCountDecrementedAfterStream(t *testing.T) {
	r := trpcgo.NewRouter(trpcgo.WithSSEMaxConnections(1))
	if err := trpcgo.VoidSubscribe(r, "events", func(ctx context.Context) (<-chan string, error) {
		ch := make(chan string)
		close(ch)
		return ch, nil
	}); err != nil {
		t.Fatal(err)
	}
	h := trpc.NewHandler(r, "/trpc")
	req := httptest.NewRequest(http.MethodGet, "/trpc/events", nil)
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if got := r.TrackSSEConnection(0); got != 0 {
		t.Fatalf("SSE connection count = %d, want 0 after stream closes", got)
	}
}

// A subscription over the connection limit is refused after its guards have
// run. A guard may return a context of its own, and the error formatter still
// learns which procedure was refused.
func TestHandler_SSEConnectionLimitErrorNamesItsProcedure(t *testing.T) {
	var seen trpcgo.ProcedureMeta
	r := trpcgo.NewRouter(
		trpcgo.WithSSEMaxConnections(1),
		trpcgo.WithErrorFormatter(func(in trpcgo.ErrorFormatterInput) any {
			seen, _ = trpcgo.GetProcedureMeta(in.Ctx)
			return in.Shape
		}),
	)
	r.UseGuard(func(context.Context) (context.Context, error) { return context.Background(), nil })
	trpcgo.MustVoidSubscribe(r, "events", func(context.Context) (<-chan string, error) {
		return make(chan string), nil
	}, trpcgo.WithMeta("fixture"))
	r.TrackSSEConnection(1) // the one connection allowed is taken
	defer r.TrackSSEConnection(-1)

	rec := httptest.NewRecorder()
	trpc.NewHandler(r, "/trpc").ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/trpc/events", nil))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429: %s", rec.Code, rec.Body)
	}
	if seen.Path != "events" || seen.Type != trpcgo.ProcedureSubscription || seen.Meta != "fixture" {
		t.Errorf("formatter metadata = %+v, want the events subscription", seen)
	}
}

// A subscription holds its connection slot from before its resolver runs, so
// a request over the limit never reaches the resolver, and one whose resolver
// is slow to return its channel still counts.
func TestHandler_SSEMaxConnectionsCoversResolverSetup(t *testing.T) {
	r := trpcgo.NewRouter(trpcgo.WithSSEMaxConnections(1))
	var calls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	if err := trpcgo.VoidSubscribe(r, "events", func(ctx context.Context) (<-chan string, error) {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
		ch := make(chan string)
		close(ch)
		return ch, nil
	}); err != nil {
		t.Fatal(err)
	}
	h := trpc.NewHandler(r, "/trpc")
	serve := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/trpc/events", nil))
		return rec
	}

	first := make(chan *httptest.ResponseRecorder)
	go func() { first <- serve() }()
	<-entered
	for range 3 {
		if rec := serve(); rec.Code != http.StatusTooManyRequests {
			t.Fatalf("status while the first resolver runs = %d, want 429: %s", rec.Code, rec.Body.String())
		}
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("resolver ran %d times, want once", n)
	}
	close(release)
	if rec := <-first; rec.Code != http.StatusOK {
		t.Fatalf("admitted subscription: status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec := serve(); rec.Code != http.StatusOK {
		t.Fatalf("after the stream ended: status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestHandler_SSEConnectionReleasedWhenSetupFails(t *testing.T) {
	r := trpcgo.NewRouter(trpcgo.WithSSEMaxConnections(1))
	if err := trpcgo.Subscribe(r, "events", func(ctx context.Context, input echoInput) (<-chan string, error) {
		return nil, trpcgo.NewError(trpcgo.CodeUnauthorized, "login required")
	}); err != nil {
		t.Fatal(err)
	}
	h := trpc.NewHandler(r, "/trpc")
	for target, want := range map[string]int{
		"/trpc/events": http.StatusUnauthorized,
		"/trpc/events?input=" + url.QueryEscape(`{"unknown":1}`): http.StatusBadRequest,
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != want {
			t.Fatalf("%s: status = %d, want %d: %s", target, rec.Code, want, rec.Body.String())
		}
		if got := r.TrackSSEConnection(0); got != 0 {
			t.Fatalf("%s: connection count = %d, want 0", target, got)
		}
	}
}

// WithSSEMaxDuration bounds the whole subscription, so a resolver that is
// still setting up when it passes is canceled as well. The subscription ends
// with a return event whether the resolver then returns its channel or the
// context's error.
func TestHandler_SSEMaxDurationCoversResolverSetup(t *testing.T) {
	var reported []*trpcgo.Error
	r := trpcgo.NewRouter(
		trpcgo.WithSSEMaxDuration(20*time.Millisecond),
		trpcgo.WithOnError(func(_ context.Context, err *trpcgo.Error, _ string) { reported = append(reported, err) }),
	)
	for path, setUp := range map[string]func(ctx context.Context) (<-chan string, error){
		"channel": func(ctx context.Context) (<-chan string, error) { return make(chan string), nil },
		"err":     func(ctx context.Context) (<-chan string, error) { return nil, ctx.Err() },
		"cause": func(ctx context.Context) (<-chan string, error) {
			return nil, fmt.Errorf("setup: %w", context.Cause(ctx))
		},
	} {
		if err := trpcgo.VoidSubscribe(r, path, func(ctx context.Context) (<-chan string, error) {
			<-ctx.Done()
			return setUp(ctx)
		}); err != nil {
			t.Fatal(err)
		}
	}
	h := trpc.NewHandler(r, "/trpc")
	for _, path := range []string{"channel", "err", "cause"} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/trpc/"+path, nil).WithContext(ctx))
		if ctx.Err() != nil {
			t.Fatalf("%s: the resolver's setup outlived WithSSEMaxDuration", path)
		}
		cancel()
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "event: return\n") {
			t.Fatalf("%s: status %d, body missing max-duration return event: %s", path, rec.Code, rec.Body.String())
		}
	}
	if len(reported) != 0 {
		t.Fatalf("a subscription ending at its maximum duration reported %v", reported)
	}
}

// Guards run before a subscription takes its connection slot, so requests a
// guard rejects never hold one, however long the guard takes.
func TestHandler_SSEGuardsRunBeforeTheSlot(t *testing.T) {
	type userKey struct{}
	entered, release := make(chan struct{}), make(chan struct{})
	r := trpcgo.NewRouter(
		trpcgo.WithSSEMaxConnections(1),
		trpcgo.WithContextCreator(func(ctx context.Context, req *http.Request) context.Context {
			if user := req.Header.Get("Authorization"); user != "" {
				return context.WithValue(ctx, userKey{}, user)
			}
			return ctx
		}),
	)
	if err := trpcgo.VoidSubscribe(r, "events", func(ctx context.Context) (<-chan string, error) {
		ch := make(chan string)
		close(ch)
		return ch, nil
	}, trpcgo.UseGuard(func(ctx context.Context) (context.Context, error) {
		if ctx.Value(userKey{}) != nil {
			return ctx, nil
		}
		close(entered)
		<-release // a slow session lookup
		return nil, trpcgo.NewError(trpcgo.CodeUnauthorized, "login required")
	})); err != nil {
		t.Fatal(err)
	}
	h := trpc.NewHandler(r, "/trpc")

	anonymous := make(chan int)
	go func() {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/trpc/events", nil))
		anonymous <- rec.Code
	}()
	<-entered
	req := httptest.NewRequest(http.MethodGet, "/trpc/events", nil)
	req.Header.Set("Authorization", "alice")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authenticated subscription: status = %d, want 200 while a guard rejects another: %s", rec.Code, rec.Body.String())
	}
	close(release)
	if code := <-anonymous; code != http.StatusUnauthorized {
		t.Fatalf("anonymous subscription: status = %d, want 401", code)
	}
	if n := r.TrackSSEConnection(0); n != 0 {
		t.Fatalf("connection count = %d, want 0", n)
	}
}

// A subscription is refused before any of its code runs when the response
// cannot be streamed.
func TestHandler_SubscriptionRequiresFlusherBeforeResolver(t *testing.T) {
	called := false
	r := setupSubscriptionRouter(t, &called)
	h := trpc.NewHandler(r, "/trpc")
	rec := &noFlushResponseWriter{}
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/trpc/events", nil))
	if rec.status != http.StatusInternalServerError || !strings.Contains(rec.body.String(), "streaming not supported") {
		t.Fatalf("status = %d, want 500 streaming not supported: %s", rec.status, rec.body.String())
	}
	if called {
		t.Fatal("the resolver ran for a response that cannot stream")
	}
}

// unwrapWriter wraps a ResponseWriter with only Unwrap, as middleware that
// records the status does; http.ResponseController reaches Flush and write
// deadlines through it.
type unwrapWriter struct{ http.ResponseWriter }

func (u unwrapWriter) Unwrap() http.ResponseWriter { return u.ResponseWriter }

// flushWriter wraps a ResponseWriter with only Flush, hiding everything else
// the server's writer supports.
type flushWriter struct{ http.ResponseWriter }

func (f flushWriter) Flush() { f.ResponseWriter.(http.Flusher).Flush() }

// Middleware wrappers reach the server's flushing and write deadlines through
// Unwrap. A wrapper without Unwrap still streams, but cannot take a write
// deadline, which the handler reports once.
func TestHandler_SSEThroughWrappedWriters(t *testing.T) {
	var reported []string
	r := trpcgo.NewRouter(
		trpcgo.WithBatching(true),
		trpcgo.WithSSEMaxDuration(200*time.Millisecond),
		trpcgo.WithSSEPingInterval(50*time.Millisecond),
		trpcgo.WithOnError(func(_ context.Context, err *trpcgo.Error, _ string) { reported = append(reported, err.Error()) }),
	)
	if err := trpcgo.VoidSubscribe(r, "idle", func(ctx context.Context) (<-chan string, error) {
		return make(chan string), nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := trpcgo.VoidQuery(r, "ping", func(ctx context.Context) (string, error) { return "pong", nil }); err != nil {
		t.Fatal(err)
	}
	for name, wrap := range map[string]func(http.ResponseWriter) http.ResponseWriter{
		"unwrap": func(w http.ResponseWriter) http.ResponseWriter { return unwrapWriter{w} },
		"flush":  func(w http.ResponseWriter) http.ResponseWriter { return flushWriter{w} },
	} {
		reported = nil
		h := trpc.NewHandler(r, "/trpc")
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			h.ServeHTTP(wrap(w), req)
		}))
		srv.Config.WriteTimeout = 50 * time.Millisecond
		srv.Start()
		for range 2 {
			resp, err := srv.Client().Get(srv.URL + "/trpc/idle")
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			// Without a deadline of its own the stream ends at the server's
			// WriteTimeout, before its maximum duration.
			if returned := err == nil && strings.Contains(string(body), "event: return\n"); returned != (name == "unwrap") {
				t.Errorf("%s: stream returned = %v (err %v): %s", name, returned, err, body)
			}
		}
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/trpc/ping,ping?batch=1", nil)
		req.Header.Set("trpc-accept", "application/jsonl")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if !strings.Contains(string(body), "pong") {
			t.Errorf("%s: JSONL batch did not stream: %s", name, body)
		}
		srv.Close()
		if want := map[string]int{"unwrap": 0, "flush": 1}[name]; len(reported) != want || want == 1 && !strings.Contains(reported[0], "write deadline") {
			t.Errorf("%s: reported %q, want %d write deadline report", name, reported, want)
		}
	}
}

// A client that stops reading blocks the server's writes, where the stream
// cannot see its maximum duration pass. The write deadline still ends the
// stream, which cancels its resolver and frees its slot.
func TestHandler_SSEMaxDurationEndsStreamToStalledReader(t *testing.T) {
	r := trpcgo.NewRouter(
		trpcgo.WithSSEMaxConnections(1),
		trpcgo.WithSSEMaxDuration(50*time.Millisecond),
		trpcgo.WithSSEPingInterval(50*time.Millisecond),
	)
	stopped := make(chan struct{})
	payload := strings.Repeat("x", 64<<10)
	if err := trpcgo.VoidSubscribe(r, "flood", func(ctx context.Context) (<-chan string, error) {
		ch := make(chan string)
		go func() {
			defer close(stopped)
			for {
				select {
				case ch <- payload:
				case <-ctx.Done():
					return
				}
			}
		}()
		return ch, nil
	}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(trpc.NewHandler(r, "/trpc"))
	defer srv.Close()
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := io.WriteString(conn, "GET /trpc/flood HTTP/1.1\r\nHost: test\r\n\r\n"); err != nil {
		t.Fatal(err)
	}

	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("resolver still running 5s into a 50ms stream whose client stopped reading")
	}
	deadline := time.Now().Add(5 * time.Second)
	for r.TrackSSEConnection(0) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the stalled stream still holds its connection slot")
		}
		time.Sleep(time.Millisecond)
	}
}

// An HTTP/2 write deadline resets the stream once it passes, with or without
// a write pending, so the stream's deadline must leave its return event time
// to go out.
// deadlineListener records the write deadline in force at each write to the
// connections it accepts.
type deadlineListener struct {
	net.Listener
	log *deadlineLog
}

func (l deadlineListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &deadlineConn{Conn: conn, log: l.log}, nil
}

type deadlineLog struct {
	mu     sync.Mutex
	writes []deadlineWrite
}

type deadlineWrite struct {
	data     string
	deadline time.Time
}

func (l *deadlineLog) all() []deadlineWrite {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.writes)
}

type deadlineConn struct {
	net.Conn
	log      *deadlineLog
	deadline time.Time // guarded by log.mu
}

func (c *deadlineConn) SetWriteDeadline(t time.Time) error {
	c.log.mu.Lock()
	c.deadline = t
	c.log.mu.Unlock()
	return c.Conn.SetWriteDeadline(t)
}

func (c *deadlineConn) SetDeadline(t time.Time) error {
	c.log.mu.Lock()
	c.deadline = t
	c.log.mu.Unlock()
	return c.Conn.SetDeadline(t)
}

func (c *deadlineConn) Write(p []byte) (int, error) {
	c.log.mu.Lock()
	c.log.writes = append(c.log.writes, deadlineWrite{string(p), c.deadline})
	c.log.mu.Unlock()
	return c.Conn.Write(p)
}

// An HTTP/2 stream's write deadline resets the stream, which itself takes a
// write to the connection. A client that reads nothing from the connection
// blocks that write with every other one, so the stream ends only when the
// connection's own write timeout closes it.
func TestHandler_SSEStalledHTTP2ConnectionNeedsWriteByteTimeout(t *testing.T) {
	newServer := func(t *testing.T, opts ...trpcgo.Option) (*trpcgo.Router, *httptest.Server, chan struct{}) {
		r := trpcgo.NewRouter(append([]trpcgo.Option{
			trpcgo.WithSSEMaxDuration(100 * time.Millisecond),
			trpcgo.WithSSEPingInterval(100 * time.Millisecond),
		}, opts...)...)
		stopped := make(chan struct{}, 1)
		payload := strings.Repeat("x", 64<<10)
		if err := trpcgo.VoidSubscribe(r, "flood", func(ctx context.Context) (<-chan string, error) {
			ch := make(chan string)
			go func() {
				defer func() { stopped <- struct{}{} }()
				for {
					select {
					case ch <- payload:
					case <-ctx.Done():
						return
					}
				}
			}()
			return ch, nil
		}); err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewUnstartedServer(trpc.NewHandler(r, "/trpc"))
		srv.EnableHTTP2 = true
		return r, srv, stopped
	}

	t.Run("reported once without one", func(t *testing.T) {
		var reported atomic.Int32
		_, srv, _ := newServer(t, trpcgo.WithOnError(func(_ context.Context, err *trpcgo.Error, path string) {
			if path != "flood" || !strings.Contains(err.Error(), "HTTP2.WriteByteTimeout") {
				t.Errorf("reported %v for %q", err, path)
			}
			reported.Add(1)
		}))
		srv.StartTLS()
		defer srv.Close()
		for range 2 {
			resp, err := srv.Client().Get(srv.URL + "/trpc/flood")
			if err != nil {
				t.Fatal(err)
			}
			if resp.ProtoMajor != 2 {
				t.Fatalf("protocol = %s, want HTTP/2", resp.Proto)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
		if n := reported.Load(); n != 1 {
			t.Fatalf("reported %d times, want once", n)
		}
	})

	t.Run("ends the stream with one", func(t *testing.T) {
		var reported atomic.Int32
		r, srv, stopped := newServer(t,
			trpcgo.WithSSEMaxConnections(1),
			trpcgo.WithOnError(func(context.Context, *trpcgo.Error, string) { reported.Add(1) }),
		)
		srv.Config.HTTP2 = &http.HTTP2Config{WriteByteTimeout: 200 * time.Millisecond}
		srv.StartTLS()
		defer srv.Close()

		stall := make(chan struct{})
		transport := srv.Client().Transport.(*http.Transport).Clone()
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return &stallingConn{Conn: conn, stall: stall, closed: make(chan struct{})}, nil
		}
		defer transport.CloseIdleConnections()
		resp, err := (&http.Client{Transport: transport}).Get(srv.URL + "/trpc/flood")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.ProtoMajor != 2 {
			t.Fatalf("protocol = %s, want HTTP/2", resp.Proto)
		}
		close(stall) // the client reads nothing from its connection from here on

		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			t.Fatal("resolver still running long after the stream's maximum duration")
		}
		deadline := time.Now().Add(5 * time.Second)
		for r.TrackSSEConnection(0) != 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if n := r.TrackSSEConnection(0); n != 0 {
			t.Fatalf("%d connection slot still held by a client that stopped reading", n)
		}
		if n := reported.Load(); n != 0 {
			t.Fatalf("reported %d errors for a server with a write timeout", n)
		}
	})
}

// stallingConn stops returning data once stall is closed, as a client that
// stops reading its socket does.
type stallingConn struct {
	net.Conn
	stall  <-chan struct{}
	closed chan struct{}
	once   sync.Once
}

func (c *stallingConn) Read(p []byte) (int, error) {
	select {
	case <-c.stall:
		<-c.closed
		return 0, net.ErrClosed
	default:
		return c.Conn.Read(p)
	}
}

func (c *stallingConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

// A ticker panics on an interval of zero or less.
func TestHandler_SSENonPositivePingIntervalIsTheDefault(t *testing.T) {
	r := trpcgo.NewRouter(trpcgo.WithSSEPingInterval(-time.Second))
	if got := r.SSEPingInterval(); got != 0 {
		t.Fatalf("SSEPingInterval() = %v, want 0 for the default", got)
	}
	if err := trpcgo.VoidSubscribe(r, "events", func(ctx context.Context) (<-chan string, error) {
		ch := make(chan string)
		close(ch)
		return ch, nil
	}); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	trpc.NewHandler(r, "/trpc").ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/trpc/events", nil))
	if !strings.Contains(rec.Body.String(), "event: return\n") {
		t.Fatalf("SSE body missing return event: %s", rec.Body.String())
	}
}

// The return event tells a tRPC client its subscription is complete. A
// stream that ends because the client's request was cancelled has not
// completed, and a client that got the event would not reconnect.
func TestHandler_SSEClientDisconnectSendsNoReturn(t *testing.T) {
	r := trpcgo.NewRouter(trpcgo.WithSSEPingInterval(time.Hour))
	started := make(chan struct{})
	if err := trpcgo.VoidSubscribe(r, "idle", func(ctx context.Context) (<-chan string, error) {
		close(started)
		return make(chan string), nil
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		trpc.NewHandler(r, "/trpc").ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/trpc/idle", nil).WithContext(ctx))
	}()
	<-started
	cancel()
	<-done
	if body := rec.Body.String(); !strings.Contains(body, "event: connected\n") || strings.Contains(body, "event: return") {
		t.Fatalf("stream of a client that went away: %s", body)
	}
}

// failingWriter fails every write after its first few, as a connection the
// client closed does.
type failingWriter struct {
	*httptest.ResponseRecorder
	mu     sync.Mutex
	writes int // writes that reached the recorder
	failed int // writes refused
}

func (w *failingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.writes >= 3 {
		w.failed++
		return 0, errors.New("connection reset")
	}
	w.writes++
	return w.ResponseRecorder.Write(p)
}

// A write that fails ends the stream: its resolver stops and nothing more is
// written to a connection that is gone.
func TestHandler_SSEWriteErrorEndsStream(t *testing.T) {
	r := trpcgo.NewRouter(trpcgo.WithSSEMaxConnections(1))
	stopped := make(chan struct{})
	if err := trpcgo.VoidSubscribe(r, "flood", func(ctx context.Context) (<-chan string, error) {
		ch := make(chan string)
		go func() {
			defer close(stopped)
			for {
				select {
				case ch <- "item":
				case <-ctx.Done():
					return
				}
			}
		}()
		return ch, nil
	}); err != nil {
		t.Fatal(err)
	}
	w := &failingWriter{ResponseRecorder: httptest.NewRecorder()}
	done := make(chan struct{})
	go func() {
		defer close(done)
		trpc.NewHandler(r, "/trpc").ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/trpc/flood", nil))
	}()
	for name, ended := range map[string]chan struct{}{"handler": done, "resolver": stopped} {
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s still running after a write failed", name)
		}
	}
	w.mu.Lock()
	failed := w.failed
	w.mu.Unlock()
	if failed != 1 {
		t.Fatalf("%d writes after the connection failed, want the stream to stop at the first", failed)
	}
	if n := r.TrackSSEConnection(0); n != 0 {
		t.Fatalf("connection count = %d, want 0", n)
	}
}

// A stream reports the error that ended it and no other. The stream is read
// an item ahead of the client, and the error of an item the client was never
// sent is not the stream's.
func TestHandler_SSEReportsOneErrorPerStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		var reported []string
		r := trpcgo.NewRouter(trpcgo.WithOnError(func(_ context.Context, err *trpcgo.Error, _ string) {
			mu.Lock()
			defer mu.Unlock()
			reported = append(reported, err.Message)
		}))
		trpcgo.MustVoidSubscribe(r, "broken", func(context.Context) (<-chan float64, error) {
			ch := make(chan float64, 2)
			ch <- math.NaN() // cannot be serialized, which ends the stream
			ch <- 2          // fails validation while the first item is written
			close(ch)
			return ch, nil
		}, trpcgo.WithOutputValidator(func(value any) error {
			if value.(float64) == 2 {
				return errors.New("invalid item")
			}
			return nil
		}))
		rec := httptest.NewRecorder()
		trpc.NewHandler(r, "/trpc").ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/trpc/broken", nil))
		// The goroutine that read the second item has finished by now.
		synctest.Wait()
		mu.Lock()
		defer mu.Unlock()
		if want := []string{"failed to serialize subscription data"}; !slices.Equal(reported, want) {
			t.Errorf("reported %q, want %q", reported, want)
		}
		if n := strings.Count(rec.Body.String(), "event: serialized-error\n"); n != 1 {
			t.Errorf("the client was sent %d errors: %s", n, rec.Body)
		}
	})
}

// An error in a stream's output hook is reported also when the client left
// before it: nothing reads the stream any more, so nothing else would report
// it.
func TestHandler_SSEReportsStreamErrorAfterClientLeft(t *testing.T) {
	reported := make(chan *trpcgo.Error, 2)
	inHook, leave := make(chan struct{}), make(chan struct{})
	r := trpcgo.NewRouter(trpcgo.WithOnError(func(_ context.Context, err *trpcgo.Error, _ string) { reported <- err }))
	if err := trpcgo.VoidSubscribe(r, "slow", func(ctx context.Context) (<-chan string, error) {
		ch := make(chan string, 1)
		ch <- "item"
		return ch, nil
	}, trpcgo.WithOutputValidator(func(any) error {
		close(inHook)
		<-leave
		panic("validator panic")
	})); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		trpc.NewHandler(r, "/trpc").ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/trpc/slow", nil).WithContext(ctx))
	}()
	<-inHook
	cancel() // the client goes away while the hook runs
	<-done
	close(leave)
	select {
	case err := <-reported:
		if _, ok := err.Cause.(*trpcgo.PanicError); !ok {
			t.Fatalf("reported %v, want the panic", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a panic in a stream hook after the client left was not reported")
	}
}

// The error callback is application code. When it panics on a stream's
// error, the panic is logged and the client still gets the error.
func TestHandler_SSEErrorCallbackPanicEndsStream(t *testing.T) {
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previous) })
	r := trpcgo.NewRouter(trpcgo.WithOnError(func(context.Context, *trpcgo.Error, string) { panic("callback panic") }))
	if err := trpcgo.VoidSubscribe(r, "broken", func(ctx context.Context) (<-chan string, error) {
		ch := make(chan string, 1)
		ch <- "item"
		return ch, nil
	}, trpcgo.WithOutputValidator(func(any) error { return errors.New("invalid item") })); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	trpc.NewHandler(r, "/trpc").ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/trpc/broken", nil))
	if body := rec.Body.String(); !strings.Contains(body, "event: serialized-error\n") || strings.Contains(body, "callback panic") {
		t.Fatalf("stream did not end with a sanitized error: %s", body)
	}
	if !strings.Contains(logs.String(), "callback panic") {
		t.Fatalf("the callback's panic was not logged: %s", logs.String())
	}
}

func TestHandler_SSEMaxDurationReturnsOverHTTP2(t *testing.T) {
	r := trpcgo.NewRouter(
		trpcgo.WithSSEMaxDuration(50*time.Millisecond),
		trpcgo.WithSSEPingInterval(500*time.Millisecond),
	)
	if err := trpcgo.VoidSubscribe(r, "idle", func(ctx context.Context) (<-chan string, error) {
		return make(chan string), nil
	}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(trpc.NewHandler(r, "/trpc"))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	resp, err := srv.Client().Get(srv.URL + "/trpc/idle")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if resp.ProtoMajor != 2 {
		t.Fatalf("protocol = %s, want HTTP/2", resp.Proto)
	}
	if err != nil {
		t.Fatalf("reading the stream: %v (body so far: %s)", err, body)
	}
	if !strings.Contains(string(body), "event: return\n") {
		t.Fatalf("SSE body missing max-duration return event: %s", body)
	}
}

// A stream takes its write deadline from WithSSEMaxDuration, so a server
// WriteTimeout that suits ordinary responses does not cut it short.
func TestHandler_SSEOutlivesServerWriteTimeout(t *testing.T) {
	r := trpcgo.NewRouter(
		trpcgo.WithSSEMaxDuration(300*time.Millisecond),
		trpcgo.WithSSEPingInterval(50*time.Millisecond),
	)
	if err := trpcgo.VoidSubscribe(r, "idle", func(ctx context.Context) (<-chan string, error) {
		return make(chan string), nil
	}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(trpc.NewHandler(r, "/trpc"))
	srv.Config.WriteTimeout = 50 * time.Millisecond
	srv.Start()
	defer srv.Close()

	resp, err := srv.Client().Get(srv.URL + "/trpc/idle")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil || !strings.Contains(string(body), "event: return\n") {
		t.Fatalf("stream ended with %v before its return event: %s", err, body)
	}
}

// The deadline a stream sets on its connection must end with it: an HTTP/1.1
// client sends its next request on the same connection.
func TestHandler_SSEWriteDeadlineEndsWithStream(t *testing.T) {
	r := trpcgo.NewRouter(
		trpcgo.WithSSEMaxDuration(200*time.Millisecond),
		trpcgo.WithSSEPingInterval(200*time.Millisecond),
	)
	if err := trpcgo.VoidSubscribe(r, "events", func(ctx context.Context) (<-chan string, error) {
		ch := make(chan string)
		close(ch)
		return ch, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := trpcgo.VoidQuery(r, "ping", func(ctx context.Context) (string, error) { return "pong", nil }); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(trpc.NewHandler(r, "/trpc"))
	writes := &deadlineLog{}
	srv.Listener = deadlineListener{srv.Listener, writes}
	srv.Start()
	defer srv.Close()
	get := func(path string) (body string, reused bool) {
		t.Helper()
		trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) { reused = info.Reused }}
		req, err := http.NewRequestWithContext(httptrace.WithClientTrace(t.Context(), trace), http.MethodGet, srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(data), reused
	}

	if body, _ := get("/trpc/events"); !strings.Contains(body, "event: return\n") {
		t.Fatalf("SSE body missing return event: %s", body)
	}
	// The server writes the end of the response after the handler returns.
	// Without a deadline, a client that stopped reading would hold the
	// connection for good.
	stream := writes.all()
	if last := stream[len(stream)-1]; !strings.HasSuffix(last.data, "0\r\n\r\n") {
		t.Fatalf("last write of the stream = %q, want the end of the chunked response", last.data)
	}
	for _, w := range stream {
		if w.deadline.IsZero() {
			t.Errorf("write %q had no deadline", w.data)
		}
	}
	time.Sleep(500 * time.Millisecond) // past the stream's write deadline
	body, reused := get("/trpc/ping")
	if !reused || !strings.Contains(body, "pong") {
		t.Fatalf("next request: reused connection = %v, body = %s; want pong on the same connection", reused, body)
	}
}

func TestHandler_PathTraversal(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc")

	req := httptest.NewRequest(http.MethodGet, "/trpc/../etc/passwd", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest && rec.Code != http.StatusNotFound {
		t.Fatalf("expected 400 or 404 for path traversal, got %d", rec.Code)
	}
}

func TestHandler_MutationGETNotAllowed(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc")

	req := httptest.NewRequest(http.MethodGet, "/trpc/greet", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 (mutations use POST), got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandler_EmptyBasePath(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "")

	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandler_ErrorCallback(t *testing.T) {
	var calledPath string
	r := trpcgo.NewRouter(
		trpcgo.WithOnError(func(ctx context.Context, err *trpcgo.Error, path string) {
			calledPath = path
		}),
	)
	if err := trpcgo.Query(r, "echo", func(ctx context.Context, input echoInput) (echoOutput, error) {
		return echoOutput{}, nil
	}); err != nil {
		t.Fatal(err)
	}

	h := trpc.NewHandler(r, "/trpc")
	req := httptest.NewRequest(http.MethodGet, "/trpc/nonexistent", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}
	if calledPath != "nonexistent" {
		t.Fatalf("expected error callback for path 'nonexistent', got %q", calledPath)
	}
}

func TestHandler_ErrorCallbackForProcedureError(t *testing.T) {
	cause := errors.New("backend failed")
	var callbackPath string
	var callbackErr *trpcgo.Error
	r := trpcgo.NewRouter(
		trpcgo.WithOnError(func(ctx context.Context, err *trpcgo.Error, path string) {
			callbackPath = path
			callbackErr = err
		}),
	)
	if err := trpcgo.VoidQuery(r, "fail", func(ctx context.Context) (string, error) {
		return "", cause
	}); err != nil {
		t.Fatal(err)
	}

	h := trpc.NewHandler(r, "/trpc")
	req := httptest.NewRequest(http.MethodGet, "/trpc/fail", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d: %s", rec.Code, rec.Body.String())
	}
	if callbackPath != "fail" {
		t.Fatalf("callback path = %q, want fail", callbackPath)
	}
	if callbackErr == nil || !errors.Is(callbackErr.Cause, cause) {
		t.Fatalf("callback error = %#v, want wrapped cause %v", callbackErr, cause)
	}
}

func TestHandler_BatchDisabled(t *testing.T) {
	called := false
	r := trpcgo.NewRouter(trpcgo.WithBatching(false))
	if err := trpcgo.VoidQuery(r, "ping", func(ctx context.Context) (string, error) {
		called = true
		return "pong", nil
	}); err != nil {
		t.Fatal(err)
	}

	h := trpc.NewHandler(r, "/trpc")
	req := httptest.NewRequest(http.MethodGet, "/trpc/ping,ping?batch=1", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for disabled batching, got %d: %s", rec.Code, rec.Body.String())
	}
	if called {
		t.Fatal("handler should not execute procedures after disabled batch rejection")
	}
}

func TestHandler_VoidQuery(t *testing.T) {
	r := setupRouter(t)
	h := trpc.NewHandler(r, "/trpc")

	req := httptest.NewRequest(http.MethodGet, "/trpc/ping", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var env struct {
		Result struct {
			Data string `json:"data"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Result.Data != "pong" {
		t.Fatalf("expected 'pong', got %q", env.Result.Data)
	}
}
