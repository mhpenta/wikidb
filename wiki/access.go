package wiki

import "context"

// Principal is the caller of one operation. The host sets it after authenticating
// a request. Nothing in a change can name a different one.
type Principal struct {
	// Actor is the identity the host verified, such as a user or an API key name.
	Actor string `json:"actor"`
	// Agent says which agent is acting for the actor, such as a model name plus an
	// instance. It is self-reported and recorded beside the actor.
	Agent string `json:"agent,omitempty"`
}

type principalKey struct{}

// WithPrincipal returns a context that carries the caller.
func WithPrincipal(ctx context.Context, principal Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, principal)
}

// PrincipalFrom returns the caller. No caller is an error, so a call that skipped
// authentication fails closed.
func PrincipalFrom(ctx context.Context) (Principal, error) {
	principal, ok := ctx.Value(principalKey{}).(Principal)
	if !ok || principal.Actor == "" {
		return Principal{}, &Error{Code: CodeUnauthenticated, Message: "no authenticated caller"}
	}
	return principal, nil
}

// Permission is something a caller may do in one wiki. Permissions do not imply
// each other.
type Permission string

const (
	// PermissionRead covers reading pages, relations, sources and history.
	PermissionRead Permission = "read"
	// PermissionWrite permits changes. Apply also requires PermissionRead.
	PermissionWrite Permission = "write"
	// PermissionAdmin covers defining page kinds and relation types.
	PermissionAdmin Permission = "admin"
)

// Authorizer decides what a caller may do. The host supplies it, because the host
// owns users, keys and grants. It returns an Error with CodeForbidden to refuse.
type Authorizer interface {
	Authorize(ctx context.Context, principal Principal, wiki Wiki, permission Permission) error
}

// AuthorizerFunc adapts a function to an Authorizer.
type AuthorizerFunc func(ctx context.Context, principal Principal, wiki Wiki, permission Permission) error

func (f AuthorizerFunc) Authorize(ctx context.Context, principal Principal, wiki Wiki, permission Permission) error {
	return f(ctx, principal, wiki, permission)
}
