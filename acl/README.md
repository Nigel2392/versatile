# ACL

Package `acl` provides concurrency-safe type and value allowlists for reflection walkers such as `clone` and `embedders`.

## Quick start

```go
package main

import (
	"context"
	"fmt"
	"reflect"
	"sync"

	"github.com/Nigel2392/versatile/acl"
)

type cacheEntry struct {
	mu    sync.Mutex
	Value string
}

type secretKey struct {
	id int
}

type taggedValue struct {
	Label string
}

func main() {
	ctx := context.Background()

	// Default OK blocks sync primitives (sync.Locker, sync.WaitGroup, etc.).
	fmt.Println("default mutex:", acl.OK.Type(ctx, reflect.TypeFor[*sync.Mutex]()))
	// Type inspects struct fields recursively; TypeShallow checks only the field type itself.
	fmt.Println("deep struct:", acl.OK.Type(ctx, reflect.TypeFor[cacheEntry]()))
	fmt.Println("shallow struct:", acl.OK.TypeShallow(ctx, reflect.TypeFor[cacheEntry]()))

	// Build a custom allowlist starting from DefaultAllowList (or NewAllowList for empty).
	list := acl.DefaultAllowList()
	list.Check(acl.CheckDisallowType[secretKey])
	list.Check(acl.CheckDisallowKind[chan int])
	list.Check(func(_ context.Context, v reflect.Value, t reflect.Type) bool {
		return t == reflect.TypeFor[taggedValue]() && v.Field(0).String() == "blocked"
	})

	fmt.Println("custom key:", list.Type(ctx, reflect.TypeFor[secretKey]()))
	fmt.Println("custom chan:", list.Type(ctx, reflect.TypeFor[chan string]()))
	fmt.Println("value blocked:", list.Value(ctx, reflect.ValueOf(taggedValue{Label: "blocked"})))
	fmt.Println("value allowed:", list.Value(ctx, reflect.ValueOf("hello")))
}
```

Output

```text
default mutex: false
deep struct: false
shallow struct: true
custom key: false
custom chan: false
value blocked: false
value allowed: true
```

## `Type` vs `TypeShallow` vs `Value`

- **`Type(ctx, t)`** checks `t` deeply: it runs registered `CheckTypeFunc` rules on `t`, unwraps pointers, slices, arrays, and maps, and recursively checks every field of struct types. `clone` uses `Type` so copying a struct containing a `sync.Mutex` anywhere inside it is rejected.
- **`TypeShallow(ctx, t)`** checks `t` shallowly: it runs `CheckTypeFunc` rules on `t` and unwraps pointers, slices, arrays, and maps, **without** inspecting struct fields. `embedders` uses `TypeShallow` per field during registration so a disallowed field (`sync.Mutex`, `*sync.Mutex`, etc.) is skipped on its own branch without rejecting sibling embedder fields on the enclosing struct.
- **`Value(ctx, val)`** runs both registered `CheckValueFunc` rules and `Type` checks against a concrete `reflect.Value`, recursively inspecting pointers, interfaces, slices, arrays, and struct fields.

## Built-in rules and helpers

- **`acl.OK`** (returned by `DefaultAllowList()`) pre-registers rules blocking standard non-copyable synchronization primitives:
  - `CheckDisallowIface[sync.Locker]` (blocks `sync.Mutex`, `sync.RWMutex`, and any type implementing `sync.Locker` on value or pointer receiver)
  - `CheckDisallowType[sync.Cond]`, `sync.Map`, `sync.Once`, `sync.Pool`, `sync.WaitGroup`
- **`NewAllowList()`** returns an empty `AllowList` with no default rules (a zero `acl.AllowList` also allows everything until `Check` is called).
- **Helper constructors**:
  - `CheckDisallowIface[T]` — blocks `t` if `t` or `*t` implements interface `T`.
  - `CheckDisallowType[T]` — blocks `t` if `t` equals, is assignable to, or is convertible to `T`.
  - `CheckDisallowKind[T]` — blocks `t` if `t.Kind() == reflect.TypeFor[T]().Kind()`.
  - `CheckDisallowPkg(pkgPaths...)` — blocks types whose `PkgPath()` matches any listed import path.

## Concurrency and caching

`AllowList` holds a shared pointer state protected by a `sync.RWMutex`, making it safe to copy by value and use concurrently across goroutines. Cached `Type` and `TypeShallow` decisions are automatically cleared whenever `Check` registers a new rule. Recursive pointer types (`type P *P`) and self-referential struct fields are tracked during traversal so checks always terminate.
