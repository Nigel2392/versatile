package embedders_test

import (
	"context"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Nigel2392/versatile/embedders"
)

type autoHook struct {
	owner any
	calls int
}

func (h *autoHook) Setup(ctx context.Context, owner any) error {
	h.owner = owner
	h.calls++
	return nil
}

type autoModel struct {
	A autoHook
	B autoHook
}

type emptyPlainModel struct {
	ID   int
	Name string
}

func TestAutoRegisterOnFirstUse(t *testing.T) {
	r := embedders.Registry[func(context.Context) error](
		embedders.Names("Setup"),
		embedders.ContextArg(true),
		embedders.EmbedValue(false, embedders.Ascend[any](1)),
	)

	// Do NOT call r.Register — Call must auto-register and run both hooks.
	obj := &autoModel{}
	if err := r.Call(obj, t.Context()); err != nil {
		t.Fatalf("Call on unregistered type failed: %v", err)
	}
	if obj.A.calls != 1 || obj.B.calls != 1 || obj.A.owner != obj || obj.B.owner != obj {
		t.Fatalf("expected both hooks invoked once with owner, got A=%+v B=%+v", obj.A, obj.B)
	}
	if got := r.Count(obj); got != 2 {
		t.Fatalf("Count = %d, want 2", got)
	}
	if got := r.Embedders[*autoHook](obj); len(got) != 2 {
		t.Fatalf("Embedders len = %d, want 2", len(got))
	}
}

func TestRegisterNeverScansTwice(t *testing.T) {
	var scans atomic.Int64
	r := embedders.Registry[func(context.Context) error](
		embedders.NamesFunc(func(typ reflect.Type) []string {
			if typ == reflect.TypeFor[autoHook]() {
				scans.Add(1)
			}
			return []string{"Setup"}
		}),
		embedders.ContextArg(true),
		embedders.EmbedValue(false, embedders.Ascend[any](1)),
	)

	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			r.Register(&autoModel{})
			r.Register((*autoModel)(nil))
			r.Register(reflect.TypeFor[autoModel]())
		})
	}
	wg.Wait()

	// autoModel has 2 autoHook fields, so exactly 1 scan of autoModel => 2 NamesFunc calls for autoHook.
	if got := scans.Load(); got != 2 {
		t.Fatalf("autoHook scanned %d times across 16 goroutines, want 2 (1 struct scan)", got)
	}
}

func TestEmptyTypeZeroAllocsOnCall(t *testing.T) {
	r := embedders.Registry[func(context.Context) error](
		embedders.Names("Setup"),
		embedders.ContextArg(true),
		embedders.EmbedValue(false, embedders.Ascend[any](1)),
	)
	obj := &emptyPlainModel{ID: 1, Name: "plain"}
	ctx := t.Context()

	// First call auto-registers emptyPlan.
	if err := r.Call(obj, ctx); err != nil {
		t.Fatal(err)
	}
	allocs := testing.AllocsPerRun(200, func() {
		if err := r.Call(obj, ctx); err != nil {
			t.Fatal(err)
		}
	})
	if allocs != 0 {
		t.Fatalf("Call on empty type allocated %.2f times/op, want 0", allocs)
	}
}

// ---------------------------------------------------------------------------
// Head-to-head benchmarks
// ---------------------------------------------------------------------------

type benchOwner interface {
	isBenchOwner()
}

type benchFieldsBag struct {
	count int
}

type benchMixin struct {
	owner benchOwner
	seen  int
}

func (m *benchMixin) OwnerOnly(owner benchOwner) {
	m.owner = owner
	m.seen++
}

func (m *benchMixin) Lifecycle(ctx context.Context, owner benchOwner) error {
	m.owner = owner
	m.seen++
	return nil
}

func (m *benchMixin) BenchFields(ctx context.Context, owner benchOwner, bag *benchFieldsBag) error {
	m.owner = owner
	bag.count++
	return nil
}

type benchSixDirect struct {
	M1, M2, M3, M4, M5, M6 benchMixin
}

func (*benchSixDirect) isBenchOwner() {}

type benchThreePtr struct {
	M1 *benchMixin
	M2 *benchMixin
	M3 *benchMixin
}

func (*benchThreePtr) isBenchOwner() {}

func BenchmarkEmptyType_Call(b *testing.B) {
	r := embedders.Registry[func(context.Context) error](
		embedders.Names("Lifecycle"),
		embedders.ContextArg(true),
		embedders.EmbedValue(false, embedders.Ascend[benchOwner](1)),
	)
	obj := &emptyPlainModel{}
	ctx := context.Background()
	_ = r.Call(obj, ctx) // warm auto-register

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = r.Call(obj, ctx)
	}
}

func BenchmarkRepeatRegister(b *testing.B) {
	r := embedders.Registry[func(context.Context) error](
		embedders.Names("Lifecycle"),
		embedders.ContextArg(true),
		embedders.EmbedValue(false, embedders.Ascend[benchOwner](1)),
	)
	obj := &benchSixDirect{}
	r.Register(obj)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		r.Register(obj)
	}
}

func BenchmarkOwnerOnly_6Hooks(b *testing.B) {
	r := embedders.Registry[func()](
		embedders.Names("OwnerOnly"),
		embedders.EmbedValue(false, embedders.Ascend[benchOwner](1)),
	)
	obj := &benchSixDirect{}
	_ = r.Call(obj)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = r.Call(obj)
	}
}

func BenchmarkLifecycle_CtxOwnerErr_6Hooks(b *testing.B) {
	r := embedders.Registry[func(context.Context) error](
		embedders.Names("Lifecycle"),
		embedders.ContextArg(true),
		embedders.EmbedValue(false, embedders.Ascend[benchOwner](1)),
	)
	obj := &benchSixDirect{}
	ctx := context.Background()
	_ = r.Call(obj, ctx)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = r.Call(obj, ctx)
	}
}

func BenchmarkFieldEmbedders_6Hooks(b *testing.B) {
	r := embedders.Registry[func(context.Context, *benchFieldsBag) error](
		embedders.Names("BenchFields"),
		embedders.OnlyDirectEmbedders(true),
		embedders.Arg(true, reflect.TypeFor[context.Context]()),
		embedders.EmbedValue(false, embedders.Ascend[benchOwner](1)),
		embedders.Arg(false, reflect.TypeFor[*benchFieldsBag]()),
	)
	obj := &benchSixDirect{}
	ctx := context.Background()
	bag := &benchFieldsBag{}
	_ = r.Call(obj, ctx, bag)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		bag.count = 0
		_ = r.Call(obj, ctx, bag)
	}
}

func BenchmarkPointerChain_3Hooks(b *testing.B) {
	r := embedders.Registry[func(context.Context, *benchFieldsBag) error](
		embedders.Names("BenchFields"),
		embedders.Arg(true, reflect.TypeFor[context.Context]()),
		embedders.EmbedValue(false, embedders.Ascend[benchOwner](1)),
		embedders.Arg(false, reflect.TypeFor[*benchFieldsBag]()),
	)
	obj := &benchThreePtr{M1: &benchMixin{}, M2: &benchMixin{}, M3: &benchMixin{}}
	ctx := context.Background()
	bag := &benchFieldsBag{}
	_ = r.Call(obj, ctx, bag)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		bag.count = 0
		_ = r.Call(obj, ctx, bag)
	}
}

func BenchmarkEmbeddersExtract_6Hooks(b *testing.B) {
	r := embedders.Registry[func()](
		embedders.Names("OwnerOnly"),
		embedders.EmbedValue(false, embedders.Ascend[benchOwner](1)),
	)
	obj := &benchSixDirect{}
	_ = r.Call(obj)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = r.Embedders[*benchMixin](obj)
	}
}