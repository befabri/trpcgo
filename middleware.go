package trpcgo

import "context"

// Middleware wraps a procedure handler. A router calls it once for each of
// its procedures it applies to, before the procedure is first served or
// called and however many handlers and calls ask for it at the same moment.
// What a middleware keeps for a procedure, such as a rate limiter, then
// lasts as long as the router. It is called for a procedure again only
// after it panicked there, when global middleware is added with
// [Router.Use], which only a router still being set up accepts, and by each
// router that merges the procedure, which runs it under its own options.
//
// A middleware may use its router while it wraps a procedure. A call that
// comes back, on the same goroutine, to the procedure being wrapped fails,
// since it could only wait for the wrap it is part of; call procedures from
// the returned handler.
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
