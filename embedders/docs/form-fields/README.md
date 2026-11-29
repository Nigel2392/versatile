# Build a form field map

Build labels from a section's currency and a caller-owned map. The registry finds
`AddPriceLabel` from the field type and supplies the direct parent and field
metadata. `field.Index` applies to `PriceSection`, one level above the hook.

```go
package main

import (
	"context"
	"fmt"
	"reflect"

	"github.com/Nigel2392/versatile/embedders"
)

type Fields map[string]string

type PriceLabel struct {
	Text string
}

type PriceSection struct {
	Currency string
	price    *PriceLabel
}

type ProductForm struct {
	Pricing PriceSection
}

func (p *PriceLabel) AddPriceLabel(fields Fields, parent *PriceSection, field reflect.StructField) {
	// STRUCT_FIELD indexes into PriceSection, the direct parent.
	key := reflect.TypeFor[PriceSection]().FieldByIndex(field.Index).Name
	p.Text = parent.Currency + " price"
	fields[key] = p.Text
}

func main() {
	reg := embedders.Registry[func(context.Context, Fields) error](
		embedders.NamesFunc(func(typ reflect.Type) []string {
			return []string{"Add" + typ.Name()}
		}),
		// The hook can omit context. Call still requires it as a caller argument.
		embedders.ContextArg(true),
		embedders.Arg(false, reflect.TypeFor[Fields]()),
		embedders.EmbedValue(false, embedders.Ascend[*PriceSection](1)),
		embedders.EmbedValue(false, embedders.STRUCT_FIELD),
	)
	// Use a typed nil to discover the fields without allocating a form.
	reg.Register((*ProductForm)(nil))
	form := &ProductForm{Pricing: PriceSection{Currency: "EUR"}}
	fields := make(Fields)
	if err := reg.Call(form, context.Background(), fields); err != nil {
		panic(err)
	}
	fmt.Println(fields["price"])
}
```

Output

```text
EUR price
```

```mermaid
flowchart TD
    A["Register typed nil *ProductForm"] --> B["Scan Pricing.price and derive AddPriceLabel"]
    B --> C{"Hook matches configured arguments and results?"}
    C -->|Yes| D["Cache the field path and argument bindings"]
    C -->|No| E["Continue scanning other fields"]
    D --> F["Call with a form, context, and destination map"]
    F --> G["Allocate price and inject *PriceSection and StructField"]
    G --> H["Write EUR price into the caller's map"]
```
