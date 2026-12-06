# Initialize nested pointer fields

Initialize a shipment route that starts out nil. A pointer receiver updates the
live route, then a value receiver reads it and updates its own copy. The same
`Ascend[any](1)` setting supplies `*Route` or `Route` according to the hook's
parameter type. `RootContext` gives the outer `*Shipment`. Because `Route` has
no `Prepare` hook itself, `Shipment.Route` uses `embedder:"initptr"` to opt into
traversal, whereas `Route.Carrier` needs no tag because `Carrier` defines
`Prepare`.

```go
package main

import (
	"context"
	"fmt"
	"reflect"

	"github.com/Nigel2392/versatile/embedders"
)

type Shipment struct {
	Reference string
	Route     *Route `embedder:"initptr"`
}

type Route struct {
	Label    string
	Carrier  *Carrier
	Snapshot Snapshot
}

type Carrier struct {
	Owner *Route
}

func (c *Carrier) Prepare(ctx context.Context, route *Route) {
	// Context holds the outer Shipment. The route argument is its nested field.
	shipment := embedders.RootContext(ctx).Root.(*Shipment)
	c.Owner = route
	route.Label = shipment.Reference + "/ground"
}

type Snapshot struct {
	Visits int
}

func (s Snapshot) Prepare(route Route) {
	// This receiver is a copy, so the model keeps its original visit count.
	s.Visits++
	fmt.Println("review", route.Label, s.Visits)
}

func main() {
	reg := embedders.Registry[func(context.Context) error](
		embedders.Names("Prepare"),
		embedders.ContextArg(true),
		embedders.EmbedValue(false, embedders.Ascend[any](1)),
	)
	reg.Register(Shipment{})
	shipment := &Shipment{Reference: "S-42"}
	// Count includes nil paths. Embedders lists the fields that already exist.
	fmt.Println("before", reg.Count(shipment), len(reg.Embedders[*Carrier](shipment)))
	// An addressable reflected value still gives hooks the original Shipment.
	if err := reg.Call(reflect.ValueOf(shipment).Elem(), context.Background()); err != nil {
		panic(err)
	}
	fmt.Println("after", shipment.Route.Carrier.Owner == shipment.Route, shipment.Route.Snapshot.Visits)
}
```

Output

```text
before 2 0
review S-42/ground 1
after true 0
```

`T` and `*T` share a cached plan. Register the exact root type for `**T` or
a defined pointer type. Invocation follows a non-nil root and allocates nil
pointers on discovered hook paths (`Route` via `embedder:"initptr"`, and
`Carrier` because `Carrier` itself defines `Prepare`). `Count` includes nil
paths and `Embedders[T]` returns the matching fields currently present.

```mermaid
flowchart TD
    A["Register Shipment and discover both Prepare hooks"] --> B["Count sees 2 paths and Embedders sees 0 carriers"]
    B --> C["Call with the addressable Shipment"]
    C --> D["Allocate Route and Carrier on the first path"]
    D --> E["Carrier uses live Route and outer Shipment to set the label"]
    E --> F["Snapshot receives copies of its field and Route"]
    F --> G["The route label is set and stored Visits stays 0"]
```
