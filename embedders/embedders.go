// Package embedders discovers and invokes methods on fields of registered structs.
package embedders

import (
	"context"
	"reflect"
)

// Embedded describes a value that accepts its enclosing type chain and field index during explicit registration.
type Embedded interface {
	RegisterTo(ctx context.Context, typeChain []reflect.Type, indexOn []int) error
}
