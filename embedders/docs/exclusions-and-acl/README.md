# Exclude fields with ACL, Boundary, and struct tags

Combine `embedders.OK` / `embedders.ACL`, the `Boundary` interface, and `embedder:"-"` tags to keep non-embedder pointers, synchronization primitives, and internal containers out of hook discovery and pointer initialization.

```go
package main

import (
	"fmt"
	"sync"

	"github.com/Nigel2392/versatile/acl"
	"github.com/Nigel2392/versatile/embedders"
)

type orderedMapIface interface {
	isOrderedMap()
}

type orderedMap[K comparable, V any] struct {
	kv map[K]V
}

func (*orderedMap[K, V]) isOrderedMap() {}

type relationMeta struct {
	Name string
}

type itemHook struct {
	Ready bool
}

func (h *itemHook) Setup() { h.Ready = true }

type relationList[T any] struct {
	Meta  *relationMeta
	Items *orderedMap[string, T]
	Bound bool
}

// Boundary stops subfield traversal while still allowing Bind on relationList itself.
func (relationList[T]) EmbedderBoundary() {}
func (r *relationList[T]) Bind()          { r.Bound = true }

type order struct {
	Mu      *sync.Mutex
	Cache   *orderedMap[string, *itemHook]
	Ignored *itemHook `embedder:"-"`
	Lines   relationList[*itemHook]
	Primary *itemHook
}

func main() {
	list := acl.DefaultAllowList()
	list.Check(acl.CheckDisallowIface[orderedMapIface])

	setup := embedders.Registry[func()](embedders.Names("Setup"), embedders.ACL(list))
	bind := embedders.Registry[func()](embedders.Names("Bind"))

	o := &order{}
	setup.Register(o)
	bind.Register(o)

	_ = setup.Call(o)
	_ = bind.Call(o)

	fmt.Println("setup hooks:", setup.Count(o))
	fmt.Println("bind hooks:", bind.Count(o))
	fmt.Println("primary ready:", o.Primary != nil && o.Primary.Ready)
	fmt.Println("lines bound:", o.Lines.Bound)
	fmt.Println("untouched:", o.Mu == nil && o.Cache == nil && o.Ignored == nil && o.Lines.Meta == nil && o.Lines.Items == nil)
}
```

Output

```text
setup hooks: 1
bind hooks: 1
primary ready: true
lines bound: true
untouched: true
```

## Choosing an exclusion mechanism

- **Default `embedders.OK` / `embedders.ACL(list)`**: Evaluates each field's type shallowly (`TypeShallow`) before matching hooks or descending. Use this to exclude `sync` primitives (blocked by default) or container/third-party types across all models via interfaces, types, kinds, or package paths.
- **`embedders.Boundary` (`EmbedderBoundary()`)**: Marks a struct type whose subfields registration must not enter. Matching hooks on the boundary type itself (`Bind` above) still run, while unrelated registries (`Setup` above) leave its pointer subfields untouched.
- **`OnlyDirectEmbedders(true)` + `embedder:"initptr"`**: Blocks all pointer fields unless a pointer field opts in with `embedder:"initptr"`.
- **`embedder:"-"`**: Skips a specific struct field unconditionally without changing the target type.

```mermaid
flowchart TD
    A["Inspect struct field during Register"] --> B{"Tag is '-' or blocked by OnlyDirectEmbedders?"}
    B -->|Yes| S["Skip field and descendants"]
    B -->|No| C{"ACL.TypeShallow allows field.Type?"}
    C -->|No| S
    C -->|Yes| D["Match hook on field type if present"]
    D --> E{"Field is a struct and not Boundary?"}
    E -->|No| R["Keep only if hook matched"]
    E -->|Yes| F["Scan subfields recursively"]
```
