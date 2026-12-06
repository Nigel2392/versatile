// Package embedders discovers and invokes methods on fields of registered structs.
package embedders

import (
	"context"
	"reflect"

	"github.com/Nigel2392/versatile/acl"
)

// OK is the default allowlist consulted during hook discovery.
// Disallowed field types and their descendants are skipped unless overridden with [ACL].
var OK = acl.DefaultAllowList()

// Embedded describes a value that accepts its enclosing type chain and field index during explicit registration.
type Embedded interface {
	RegisterTo(ctx context.Context, typeChain []reflect.Type, indexOn []int) error
}

// Boundary marks a struct type whose subfields registration must not traverse.
// If the type itself exposes a matching hook method, that hook is still registered.
type Boundary interface {
	EmbedderBoundary()
}
