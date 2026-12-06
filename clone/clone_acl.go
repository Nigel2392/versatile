package clone

import (
	"context"
	"reflect"

	"github.com/Nigel2392/versatile/acl"
)

const UNKNOWN_FLAG_FALLBACK = acl.UNKNOWN_FLAG_FALLBACK

type (
	AllowList              = acl.AllowList
	ClonableCheckTypeFunc  = acl.CheckTypeFunc
	ClonableCheckValueFunc = acl.CheckValueFunc
	ClonableCheckFunc      = acl.CheckFunc
)

// OK is the default allowlist used by [State] to block non-clonable types.
var OK = acl.DefaultAllowList()

// NewAllowList returns a new empty allowlist.
func NewAllowList() AllowList {
	return acl.NewAllowList()
}

// CheckDisallowIface returns true if t (or *t when t is not a pointer) implements TYPE.
func CheckDisallowIface[TYPE any](ctx context.Context, t reflect.Type) bool {
	return acl.CheckDisallowIface[TYPE](ctx, t)
}

// CheckDisallowType returns true if t matches, is assignable to, or is convertible to TYPE.
func CheckDisallowType[TYPE any](ctx context.Context, t reflect.Type) bool {
	return acl.CheckDisallowType[TYPE](ctx, t)
}

// CheckDisallowKind returns true if t has the same kind as TYPE.
func CheckDisallowKind[TYPE any](ctx context.Context, t reflect.Type) bool {
	return acl.CheckDisallowKind[TYPE](ctx, t)
}
