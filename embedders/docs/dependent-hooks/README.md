# Run dependent hooks in a chosen order

Use `Collect` when one hook needs data from another. Each returned function
runs a single hook and returns its typed data and error. Here the receipt is
declared first, so the caller runs the discount function before the receipt.

```go
package main

import (
	"errors"
	"fmt"

	"github.com/Nigel2392/versatile/embedders"
)

var errDiscountRequired = errors.New("prepare the discount before the receipt")

type Checkout struct {
	Subtotal int
	Receipt  Receipt
	Discount Discount
}

type Receipt struct{}

func (Receipt) Preview(order *Checkout) (string, int, error) {
	if !order.Discount.Ready {
		return "receipt", 0, errDiscountRequired
	}
	return "receipt", order.Subtotal - order.Discount.Amount, nil
}

type Discount struct {
	Amount int
	Ready  bool
}

func (d *Discount) Preview(order *Checkout) (string, int) {
	d.Amount = order.Subtotal / 10
	d.Ready = true
	return "discount", d.Amount
}

func main() {
	reg := embedders.Registry[func() (string, int, error)](
		embedders.Names("Preview"),
		embedders.EmbedValue(false, embedders.Ascend[*Checkout](1)),
	)
	reg.Register(Checkout{})
	order := &Checkout{Subtotal: 2500}
	// Collect binds in field order and leaves the checkout untouched.
	hooks := reg.Collect(order)
	// This receipt runs before its prerequisite to demonstrate the original error.
	label, cents, err := hooks[0]()
	fmt.Println(label, cents, err == errDiscountRequired)
	// Call Discount before Receipt to satisfy the dependency.
	for _, i := range []int{1, 0} {
		label, cents, err := hooks[i]()
		if err != nil {
			panic(err)
		}
		fmt.Println(label, cents)
	}
}
```

Output

```text
receipt 0 true
discount 250
receipt 2250
```

`Call` runs the hooks in declaration order and returns the first error with its
field path. `Func` uses the same order and also returns the data from the last
hook it ran. Use `Collect` to choose the order and retain every hook's results.

```mermaid
flowchart TD
    A["Register Checkout"] --> B["Collect callbacks for Receipt and Discount"]
    B --> C["Try Receipt before preparing Discount"]
    C --> D["Receive receipt data and the original dependency error"]
    D --> E["Invoke Discount and store the amount on Checkout"]
    E --> F["Invoke Receipt and read the discounted total"]
```
