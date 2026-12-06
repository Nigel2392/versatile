package embedders_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Nigel2392/versatile/embedders"
)

type checkedField struct {
	err error
}

func (c *checkedField) Check(order *[]string, field reflect.StructField) error {
	*order = append(*order, field.Name)
	return c.err
}

type checkBranch struct {
	second checkedField
	third  *checkedField
}

type checkModel struct {
	first  checkedField
	branch *checkBranch `embedder:"initptr"`
	last   *checkedField
}

func TestCallStopsAtNestedError(t *testing.T) {
	r := embedders.Registry[func(*[]string) error](
		embedders.Names("Check"),
		embedders.Arg(false, reflect.TypeFor[*[]string]()),
		embedders.EmbedValue(false, embedders.STRUCT_FIELD),
	)
	failure := errors.New("check failed")
	obj := &checkModel{branch: &checkBranch{second: checkedField{err: failure}}}
	r.Register(obj)
	if count := r.Count(obj); count != 4 {
		t.Fatalf("registered %d hooks, want four", count)
	}

	var order []string
	err := r.Call(obj, &order)
	if !errors.Is(err, failure) || !strings.Contains(err.Error(), "branch.second") {
		t.Fatalf("Call error = %v, want branch.second wrapping %v", err, failure)
	}
	if !slices.Equal(order, []string{"first", "second"}) || obj.branch.third != nil || obj.last != nil {
		t.Fatalf("hooks ran or allocated past the failing field: %v", order)
	}

	obj.branch.second.err = nil
	order = nil
	if err := r.Call(obj, &order); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(order, []string{"first", "second", "third", "last"}) || obj.branch.third == nil || obj.last == nil {
		t.Fatalf("retry did not complete all four hooks: %v", order)
	}
}

func TestWalkDoesNotExposeCachedIndexes(t *testing.T) {
	r := embedders.Registry[func(*[]string) error](
		embedders.Names("Check"),
		embedders.Arg(false, reflect.TypeFor[*[]string]()),
		embedders.EmbedValue(false, embedders.ROOT_STRUCT_FIELD),
	)
	obj := &checkModel{}
	r.Register(obj)
	for range 2 {
		var names []string
		if stop := r.Walk(obj, func(depth int, field reflect.StructField) bool {
			if depth != len(field.Index)-1 || field.Index[0] < 0 {
				t.Fatalf("corrupt descriptor for %s: %v at depth %d", field.Name, field.Index, depth)
			}
			names = append(names, field.Name)
			field.Index[0] = -1
			return false
		}); stop {
			t.Fatal("Walk stopped early")
		}
		if want := []string{"first", "branch", "second", "third", "last"}; !slices.Equal(names, want) {
			t.Fatalf("walked %v, want %v", names, want)
		}
	}

	var order []string
	if err := r.Call(obj, &order); err != nil || len(order) != 4 {
		t.Fatalf("Walk affected cached calls: %v, %v", order, err)
	}
}

type concreteHookError struct{ text string }

func (e concreteHookError) Error() string { return e.text }

type numericHook int

func (n numericHook) Show(out *[]int) concreteHookError {
	*out = append(*out, int(n))
	return concreteHookError{"reported value"}
}

type typedNilHook struct{ called bool }

func (h *typedNilHook) Show(_ *[]int) *concreteHookError {
	h.called = true
	return nil
}

type numberModel struct {
	ok     typedNilHook
	number *numericHook
}

func TestConcreteErrorsAndValueReceivers(t *testing.T) {
	r := embedders.Registry[func(*[]int) error](
		embedders.Names("Show"), embedders.Arg(false, reflect.TypeFor[*[]int]()),
	)
	r.Register((*numberModel)(nil))
	obj := &numberModel{}
	var out []int
	err := r.Call(obj, &out)
	var reported concreteHookError
	if !errors.As(err, &reported) || reported.text != "reported value" {
		t.Fatalf("Call error = %v, want concrete value error", err)
	}
	if !obj.ok.called || obj.number == nil || !slices.Equal(out, []int{0}) {
		t.Fatalf("Call did not initialize and invoke both receivers: %v, %v", obj, out)
	}
	*obj.number = 45
	out = nil
	if err := r.Call(obj, &out); err == nil || !slices.Equal(out, []int{45}) {
		t.Fatalf("value receiver did not see the existing field: %v, %v", out, err)
	}
}

type recordedContext struct{ ctx context.Context }

func (r *recordedContext) Keep(ctx context.Context) { r.ctx = ctx }

type contextModel struct {
	recorder recordedContext
}

func TestHookCanRetainContext(t *testing.T) {
	r := embedders.Registry[func(context.Context)](
		embedders.Names("Keep"), embedders.ContextArg(false),
	)
	obj := &contextModel{}
	r.Register(obj)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reflected := reflect.ValueOf(obj).Elem()
	if err := r.Call(reflected, ctx); err != nil {
		t.Fatal(err)
	}
	if got := embedders.RootContext(obj.recorder.ctx).Root; got != obj {
		t.Fatalf("context root = %T %p, want %p", got, got, obj)
	}
	cancel()
	if !errors.Is(obj.recorder.ctx.Err(), context.Canceled) {
		t.Fatalf("retained context error = %v, want canceled", obj.recorder.ctx.Err())
	}
}

type counterHook struct{ calls int }

func (h *counterHook) Increment() { h.calls++ }

type counterModel[T any] struct{ counterHook }

func exerciseConcurrentRegistry[T any](t *testing.T, r *embedders.MethodRegistry[func()]) {
	t.Helper()
	obj := &counterModel[T]{}
	for range 64 {
		r.Register(obj)
		if err := r.Call(obj); err != nil {
			t.Error(err)
			return
		}
		if count := r.Count(obj); count != 1 {
			t.Errorf("count for %T = %d, want 1", obj, count)
			return
		}
	}
	if obj.calls != 64 {
		t.Errorf("%T hook called %d times, want 64", obj, obj.calls)
	}
}

func TestRegistryPublishesPlansConcurrently(t *testing.T) {
	r := embedders.Registry[func()](embedders.Names("Increment"))
	var wg sync.WaitGroup
	wg.Go(func() { exerciseConcurrentRegistry[int](t, r) })
	wg.Go(func() { exerciseConcurrentRegistry[string](t, r) })
	wg.Go(func() { exerciseConcurrentRegistry[float64](t, r) })
	wg.Go(func() { exerciseConcurrentRegistry[int](t, r) })
	wg.Wait()
}

type childInitializer struct {
	state string
}

func (c *childInitializer) Initialize(out *[]string) {
	*out = append(*out, c.state)
	c.state = "ready"
}

type parentInitializer struct {
	child *childInitializer
}

func (p *parentInitializer) Initialize(out *[]string) {
	*out = append(*out, "parent")
	p.child = &childInitializer{state: "selected by parent"}
}

func TestOuterHookCanInitializeNestedReceiver(t *testing.T) {
	r := embedders.Registry[func(*[]string)](
		embedders.Names("Initialize"),
		embedders.Arg(false, reflect.TypeFor[*[]string]()),
	)
	obj := &struct{ parent parentInitializer }{}
	r.Register(obj)
	for range 2 {
		previouslyInstalled := obj.parent.child
		var order []string
		if err := r.Call(obj, &order); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(order, []string{"parent", "selected by parent"}) {
			t.Fatalf("initialization order = %v", order)
		}
		if obj.parent.child == previouslyInstalled || obj.parent.child.state != "ready" {
			t.Fatal("nested hook did not run on the instance installed by the parent")
		}
	}
}
