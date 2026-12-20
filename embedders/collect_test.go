package embedders_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Nigel2392/versatile/embedders"
)

type collectionLabel string

func (s collectionLabel) String() string { return string(s) }

type collectionFunc func(context.Context, string) (fmt.Stringer, int, error)

type collectionModel struct {
	first  *collectionEdge
	branch *collectionBranch
	last   *collectionEdge
}

type collectionEdge struct {
	owner *collectionModel
	ctx   context.Context
	calls int
	err   error
}

func (e *collectionEdge) Capture(ctx context.Context, key string, owner *collectionModel, field reflect.StructField) (collectionLabel, int, error) {
	e.owner, e.ctx = owner, ctx
	e.calls++
	return collectionLabel(field.Name + ":" + key), e.calls, e.err
}

type collectionBranch struct {
	child *collectionChild
	owner *collectionModel
	calls int
	err   error
}

func (b *collectionBranch) Capture(key string, owner *collectionModel) (collectionLabel, int) {
	b.owner = owner
	b.calls++
	b.child = &collectionChild{label: key, err: b.err}
	return "branch", b.calls
}

type collectionChild struct {
	owner *collectionBranch
	ctx   context.Context
	label string
	calls int
	err   error
}

func (c *collectionChild) Capture(ctx context.Context, key string, owner *collectionBranch, field reflect.StructField) (collectionLabel, int, error) {
	c.owner, c.ctx = owner, ctx
	c.calls++
	return collectionLabel(field.Name + ":" + c.label + ":" + key), c.calls, c.err
}

func collectionRegistry() *embedders.MethodRegistry[collectionFunc] {
	return embedders.Registry[collectionFunc](
		embedders.Names("Capture"),
		embedders.ContextArg(true),
		embedders.Arg(false, reflect.TypeFor[string]()),
		embedders.EmbedValue(false, embedders.Ascend[any](1)),
		embedders.EmbedValue(true, embedders.STRUCT_FIELD),
	)
}

func assertCollectionValues(t *testing.T, result fmt.Stringer, calls int, wantLabel string, wantCalls int) {
	t.Helper()
	if result != collectionLabel(wantLabel) || calls != wantCalls {
		t.Fatalf("results = %v, %d; want %q, %d", result, calls, wantLabel, wantCalls)
	}
}

func TestCollectReturnsTypedHooksWithoutInvokingThem(t *testing.T) {
	r := collectionRegistry()
	obj := &collectionModel{}
	if got := r.Collect(obj); len(got) != 0 {
		t.Fatalf("Collect of an unregistered object yielded %d callbacks", len(got))
	}
	r.Register(obj)
	var callbacks []collectionFunc = r.Collect(reflect.ValueOf(obj).Elem())
	if len(callbacks) != 4 || obj.first != nil || obj.branch != nil || obj.last != nil {
		t.Fatal("Collect did not return all four callbacks without allocating pointer fields")
	}

	type callerKey struct{}
	ctx := context.WithValue(t.Context(), callerKey{}, "caller")
	result, calls, err := callbacks[0](ctx, "start")
	if err != nil {
		t.Fatal(err)
	}
	assertCollectionValues(t, result, calls, "first:start", 1)
	if obj.first.owner != obj || embedders.RootContext(obj.first.ctx).Root != obj || obj.first.ctx.Value(callerKey{}) != "caller" {
		t.Fatal("first callback did not inject the owner, root, and caller context")
	}
	if obj.branch != nil || obj.last != nil {
		t.Fatal("the first callback invoked or initialized an unrelated field")
	}

	result, calls, err = callbacks[1](ctx, "original")
	if err != nil {
		t.Fatal(err)
	}
	assertCollectionValues(t, result, calls, "branch", 1)
	if obj.branch.owner != obj || obj.branch.child == nil || obj.branch.child.calls != 0 {
		t.Fatal("branch callback did not leave its selected child ready for separate invocation")
	}
	original := obj.branch.child

	result, calls, err = callbacks[2](ctx, "visit")
	if err != nil {
		t.Fatal(err)
	}
	assertCollectionValues(t, result, calls, "child:original:visit", 1)
	if original.owner != obj.branch || embedders.RootContext(original.ctx).Root != obj {
		t.Fatal("child callback did not receive its immediate owner and outer root")
	}

	result, calls, err = callbacks[1](ctx, "replacement")
	if err != nil {
		t.Fatal(err)
	}
	assertCollectionValues(t, result, calls, "branch", 2)
	result, calls, err = callbacks[2](ctx, "revisit")
	if err != nil {
		t.Fatal(err)
	}
	assertCollectionValues(t, result, calls, "child:replacement:revisit", 1)
	if obj.branch.child == original || original.calls != 1 {
		t.Fatal("collected child callback reused the previous pointer")
	}

	failure := errors.New("last hook failed")
	obj.last = &collectionEdge{err: failure}
	result, calls, err = callbacks[3](ctx, "finish")
	assertCollectionValues(t, result, calls, "last:finish", 1)
	if err != failure {
		t.Fatalf("collected hook error = %v, want original error %v", err, failure)
	}
}

func TestCallAndFuncHandleHookDataAndErrors(t *testing.T) {
	r := collectionRegistry()
	r.Register((*collectionModel)(nil))
	failure := errors.New("child hook failed")
	for _, tc := range []struct {
		name string
		run  func(*testing.T, *collectionModel) error
	}{
		{"Call", func(t *testing.T, obj *collectionModel) error {
			return r.Call(obj, t.Context(), "fail")
		}},
		{"Func", func(t *testing.T, obj *collectionModel) error {
			result, calls, err := r.Func(obj)(t.Context(), "fail")
			assertCollectionValues(t, result, calls, "child:fail:fail", 1)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			obj := &collectionModel{branch: &collectionBranch{err: failure}}
			err := tc.run(t, obj)
			if err == failure || !errors.Is(err, failure) || !strings.HasPrefix(err.Error(), "branch.child:") {
				t.Fatalf("aggregate error = %v, want a wrapped branch.child failure", err)
			}
			if obj.first.calls != 1 || obj.branch.calls != 1 || obj.branch.child.calls != 1 || obj.last != nil {
				t.Fatal("aggregate should invoke earlier hooks and stop at the failing hook")
			}
		})
	}

	obj := &collectionModel{}
	result, calls, err := r.Func(obj)(t.Context(), "finish")
	if err != nil {
		t.Fatal(err)
	}
	assertCollectionValues(t, result, calls, "last:finish", 1)
	if obj.first.calls != 1 || obj.branch.calls != 1 || obj.branch.child.calls != 1 || obj.last.calls != 1 {
		t.Fatal("successful aggregate did not invoke each registered hook once")
	}
}

type collectionFailure struct{}

func (*collectionFailure) Error() string { return "concrete hook error" }

type collectionResultHook struct{ err *collectionFailure }

func (h *collectionResultHook) Store() (*string, []int, *collectionFailure) {
	return nil, []int{4, 8}, h.err
}

func TestCollectPreservesAssignableResultsAndTypedNilData(t *testing.T) {
	r := embedders.Registry[func() (any, []int, error)](embedders.Names("Store"))
	obj := &struct{ hook collectionResultHook }{}
	r.Register(obj)
	callbacks := r.Collect(obj)
	if len(callbacks) != 1 {
		t.Fatalf("Collect yielded %d callbacks, want one", len(callbacks))
	}
	ptr, numbers, err := callbacks[0]()
	if got, ok := ptr.(*string); !ok || got != nil || !slices.Equal(numbers, []int{4, 8}) || err != nil {
		t.Fatalf("results = %#v, %v, %v; want typed nil data, [4 8], and nil error", ptr, numbers, err)
	}
	obj.hook.err = &collectionFailure{}
	_, _, err = callbacks[0]()
	if err != obj.hook.err {
		t.Fatalf("error = %v, want the hook's original concrete error", err)
	}
}

type collectionPlainHook struct{}

func (collectionPlainHook) Store() (int, bool) { return 12, true }

func TestCollectAndFuncWithDataOnly(t *testing.T) {
	r := embedders.Registry[func() (int, bool)](embedders.Names("Store"))
	obj := &struct{ hook collectionPlainHook }{}
	if n, ok := r.Func(obj)(); n != 12 || !ok {
		t.Fatalf("unregistered Func auto-registered results = %d, %t; want 12, true", n, ok)
	}
	r.Register(obj)
	callbacks := r.Collect(obj)
	if len(callbacks) != 1 {
		t.Fatalf("Collect yielded %d callbacks, want one", len(callbacks))
	}
	for _, fn := range []func() (int, bool){callbacks[0], r.Func(obj)} {
		if n, ok := fn(); n != 12 || !ok {
			t.Fatalf("data-only results = %d, %t; want 12, true", n, ok)
		}
	}
	if err := r.Call(obj); err != nil {
		t.Fatal(err)
	}
}
