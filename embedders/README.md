# Embedders

Register a model type once, then run hooks on its fields for each instance.
The model itself needs no special interface.

## Quick start

```go
package main

import (
	"fmt"
	"strings"

	"github.com/Nigel2392/versatile/embedders"
)

type Article struct{ Slug Slug }
type Slug struct{ Value string }

func (s *Slug) Normalize() { s.Value = strings.ToLower(s.Value) }

func main() {
	// Register the type once to reuse its cached hook plan.
	reg := embedders.Registry[func() error](embedders.Names("Normalize"))
	reg.Register(Article{})
	// Pass an addressable model so Normalize can update the field.
	article := &Article{Slug: Slug{Value: "New-Article"}}
	if err := reg.Call(article); err != nil {
		panic(err)
	}
	fmt.Println(article.Slug.Value)
}
```

## Practical examples

Each guide includes a runnable Go example and a flowchart.

- [Build a form field map](docs/form-fields/README.md) with caller arguments, generated method names, and parent-relative field metadata.
- [Initialize nested pointer fields](docs/nested-pointers/README.md) and see which object the pointer receiver, value receiver, and context each get.
- [Run dependent hooks in a chosen order](docs/dependent-hooks/README.md) with `Collect`, typed results, and errors from individual hooks.
- [Prepare a search index before saving a catalog](docs/lifecycle-hooks/README.md) with the `embedder` adapter and two lifecycle phases.
- [Exclude fields with ACL, Boundary, and struct tags](docs/exclusions-and-acl/README.md) to block non-embedder types, protect internal pointers, and stop subfield traversal.

## Defaults to know

- `Register(T{})` covers `T` and `*T`. Invoke on a non-nil pointer or an addressable `reflect.Value`. Invocation allocates nil pointers on hook paths.
- `OnlyDirectEmbedders(true)` follows value fields and pointer fields tagged `embedder:"initptr"`. Each pointer field opts in independently, so tagging `Category.TreeNode` still keeps an untagged `Product.Category` relationship outside the plan.
- Fields tagged `embedder:"-"` and types disallowed by the registry's [`ACL`](../acl/README.md) (default `embedders.OK`, blocking `sync` primitives) are skipped during discovery. Types implementing `Boundary` (`EmbedderBoundary()`) still run their own matching hook while keeping their subfields out of the plan.
- `Call` visits fields in declaration order, with outer hooks before nested hooks. It stops at the first error and adds the field path. `Func` also returns the last invoked hook's data. `Collect` returns separate typed functions that preserve each hook's data and original error.
- If an anonymous field exposes the same hook signature as its containing field, discovery follows the anonymous field. Use `PreferMethod[T]("Name")` to also consider the method on `T`. This uses Go method sets and works in stripped builds.

## Benchmarks

Measured on Go 1.27.3, Windows amd64, and an AMD Ryzen 9 8940HX with
`-cpu=1 -benchtime=5s -benchmem`. The fastest cases hit Go's one-billion-iteration
limit before five seconds.
In the hook cases, both implementations call the same non-inlined pointer-receiver method, which
increments a counter.

### Workload definitions

- **Depth** counts fields from the root to the hook receiver. `root.Next.Next` has depth 2.
- **Reused model** means every timed call uses the same root and already initialized chain.
- **Fresh chain** means each timed iteration creates a new root and chain. Registry `Call` starts with nil links and allocates them on the way to the hook. Direct Go builds the chain explicitly and invokes the same hook.
- **Cache miss** means the registry has no cached hook plan for the input type. It may have plans for other types.
- **One hook at every level** means a depth-8 chain runs eight hooks per operation. In the single-hook cases, the hook lives on the leaf.

These are separate benchmarks. `b.Loop()` times each loop body.

**Reused model**

```go
reg.Register((*Root)(nil))
root := buildChain(depth)
for b.Loop() {
	if err := reg.Call(root, uint64(3)); err != nil {
		b.Fatal(err)
	}
}
```

**Fresh chain**

```go
reg.Register((*Root)(nil))
for b.Loop() {
	root := &Root{} // Next starts nil.
	if err := reg.Call(root, uint64(3)); err != nil {
		b.Fatal(err)
	}
}
```

| Work per operation | Depth | Direct Go | Registry `Call` | Allocations/op |
| --- | ---: | ---: | ---: | ---: |
| Cache miss, registry with no hooks | — | — | 3.55 ns | 0 |
| Cache miss, registry with hooks for other types | — | — | 6.63 ns | 0 |
| One hook on a reused model | 1 | 1.27 ns | 128.4 ns | 0 |
| One hook on a reused model | 8 | 2.46 ns | 181.8 ns | 0 |
| One hook on a reused model | 32 | 10.81 ns | 353.7 ns | 0 |
| One hook on a reused model | 64 | 27.10 ns | 588.7 ns | 0 |
| One hook at every level on a reused model | 8 | 15.33 ns | 1.179 µs | 0 |
| One hook at every level on a reused model | 32 | 64.45 ns | 7.770 µs | 0 |
| Allocate a fresh chain and call one hook | 32 | 345.8 ns | 1.334 µs | 33 |
| Allocate a fresh chain and call one hook | 64 | 819.7 ns | 2.514 µs | 65 |

Cache misses return before walking fields or invoking a hook. A cache hit
reuses the discovered hook path, walks the live fields, then invokes the method
through reflection. A single leaf hook takes one walk of depth `d`. With a hook
at every level, the registry walks from the root for each hook, visiting
`1 + 2 + … + d` fields in total.

The 33 fresh-chain allocations at depth 32 are one root and 32 pointed-to nodes.
