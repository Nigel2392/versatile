# Prepare a search index before saving a catalog

Use the `embedder` adapter for named lifecycle phases. `Init` discovers
`SetupEmbedded` hooks and `PreSave` discovers `PreSaveEmbedded` hooks.
Register the catalog on both registries, then bind an instance in phase order.

```go
package main

import (
	"context"
	"fmt"
	"reflect"

	"github.com/Nigel2392/versatile/embedders/embedder"
)

type Catalog struct {
	Site    string
	Section Section
}

type Section struct {
	Slug  string
	Index *SearchIndex
}

type SearchIndex struct {
	owner *Section
	Key   string
}

func (s *SearchIndex) SetupEmbedded(owner *Section) {
	s.owner = owner
}

func (s *SearchIndex) PreSaveEmbedded(ctx context.Context, owner *Section, field reflect.StructField) error {
	if s.owner != owner {
		return fmt.Errorf("initialize the index for %s before saving", owner.Slug)
	}
	// The root is the catalog. The owner is the immediate section.
	root := embedder.RootContext(ctx).Root.(*Catalog)
	s.Key = root.Site + "/" + owner.Slug
	fmt.Println(s.Key, field.Index)
	return nil
}

func main() {
	// Setup and pre-save have separate registries and cache different hooks.
	embedder.Init.Register((*Catalog)(nil))
	embedder.PreSave.Register((*Catalog)(nil))
	catalog := &Catalog{Site: "shop", Section: Section{Slug: "tools"}}
	ctx := context.Background()
	// Setup allocates the nil index and binds its owner for pre-save.
	if err := embedder.Init.Bind(ctx, catalog); err != nil {
		panic(err)
	}
	if err := embedder.PreSave.Bind(ctx, catalog); err != nil {
		panic(err)
	}
}
```

Output

```text
shop/tools [1 1]
```

The adapter uses root-relative field indexes. Here `[1 1]` selects `Section`
on `Catalog`, then `Index` on `Section`. The hook still receives `*Section`
as its direct parent.

```mermaid
flowchart TD
    A["Register Catalog on Init and PreSave"] --> B["Init.Bind allocates Section.Index"]
    B --> C["SetupEmbedded stores the live Section pointer"]
    C --> D["PreSave.Bind injects the Section, Catalog context, and root-relative path"]
    D --> E{"Index was initialized for this Section?"}
    E -->|Yes| F["Store shop/tools at field path 1,1"]
    E -->|No| G["Return the initialization error"]
```
