package trpcgo

import "context"

// Middleware wraps a procedure handler. The router calls it each time it
// builds its procedures: for a server-side call that follows a change while
// the router is set up, and a last time when the router is sealed. From then
// on every handler of the router and its server-side calls run the same
// wrapped handler, so what a middleware keeps for a procedure, such as a
// rate limiter, lasts as long as the router. Handlers created for one router
// at the same moment may each build its procedures, and one result is kept.
//
// A middleware uses its router from the handler it returns. Calling [Call],
// [Router.RawCall], [Router.BuildProcedureMap], [Router.Seal] or
// trpc.NewHandler while it wraps a procedure builds the procedures within
// themselves without end.
type Middleware func(next HandlerFunc) HandlerFunc

// Guard admits or rejects a call before its input is decoded or validated,
// so a request that fails authentication never reaches the input's decoder,
// the validator, or any middleware. It returns the context the call goes on
// with, such as one carrying the authenticated user, or an error that ends
// the call. A nil context keeps the one it was given. [GetProcedureMeta]
// tells it which procedure is called.
type Guard func(ctx context.Context) (context.Context, error)

// Chain composes multiple middleware into one, applied left-to-right.
func Chain(mws ...Middleware) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		for i := len(mws) - 1; i >= 0; i-- {
			next = mws[i](next)
		}
		return next
	}
}

// admit runs guards in order, each with the context the one before returned.
// A guard that returns a nil context leaves it unchanged.
func admit(ctx context.Context, guards []Guard) (context.Context, error) {
	for _, guard := range guards {
		next, err := guard(ctx)
		if err != nil {
			return nil, err
		}
		if next != nil {
			ctx = next
		}
	}
	return ctx, nil
}

func applyMiddleware(handler HandlerFunc, global []Middleware, perProc []Middleware) HandlerFunc {
	for i := len(perProc) - 1; i >= 0; i-- {
		handler = perProc[i](handler)
	}
	for i := len(global) - 1; i >= 0; i-- {
		handler = global[i](handler)
	}
	return handler
}
