package acl_test

import (
	"context"
	"reflect"
	"sync"
	"testing"

	"github.com/Nigel2392/versatile/acl"
)

func TestIsAllowedType_BasicTypes(t *testing.T) {
	allowed := []any{
		1,
		"string",
		3.14,
		[]int{1, 2, 3},
		map[string]int{"a": 1},
		struct{ A int }{},
		(*int)(nil),
		[]*string{},
	}

	for _, v := range allowed {
		typ := reflect.TypeOf(v)
		if !acl.OK.Type(t.Context(), typ) {
			t.Errorf("expected type %v to be allowed", typ)
		}
		if !acl.OK.TypeShallow(t.Context(), typ) {
			t.Errorf("expected type %v to be shallow-allowed", typ)
		}
	}
}

func TestIsAllowedType_DisallowedSyncTypes(t *testing.T) {
	disallowed := []any{
		sync.Mutex{},
		sync.RWMutex{},
		sync.Cond{},
		sync.Map{},
		sync.Once{},
		sync.Pool{},
		sync.WaitGroup{},
		&sync.Mutex{},
		[]sync.Mutex{},
		[1]sync.WaitGroup{},
	}

	for _, v := range disallowed {
		val := reflect.ValueOf(&v).Elem().Elem()
		if acl.OK.Type(t.Context(), val.Type()) {
			t.Errorf("expected type %v to be disallowed", val.Type())
		}
		if acl.OK.TypeShallow(t.Context(), val.Type()) {
			t.Errorf("expected type %v to be shallow-disallowed", val.Type())
		}
	}
}

func TestIsAllowedValue_BasicValues(t *testing.T) {
	allowed := []any{
		100,
		"test",
		[]string{"hello", "world"},
		map[int]bool{1: true},
	}

	for _, v := range allowed {
		val := reflect.ValueOf(v)
		if !acl.OK.Value(t.Context(), val) {
			t.Errorf("expected value of type %v to be allowed", val.Type())
		}
	}
}

type mutexStruct struct {
	mu sync.Mutex
}

type hasEmbeddedMutexStruct struct {
	muS mutexStruct
}

func TestIsAllowedValue_Interface(t *testing.T) {
	var validIface any = 42
	if !acl.OK.Value(t.Context(), reflect.ValueOf(&validIface).Elem()) {
		t.Errorf("expected interface containing int to be allowed")
	}

	var invalidIface any = sync.Mutex{}
	if acl.OK.Value(t.Context(), reflect.ValueOf(&invalidIface).Elem()) {
		t.Errorf("expected interface containing sync.Mutex to be disallowed")
	}

	var emptyIface any
	if !acl.OK.Value(t.Context(), reflect.ValueOf(&emptyIface).Elem()) {
		t.Errorf("expected nil interface to be allowed")
	}
}

func TestIsAllowedValue_StructWithMutex(t *testing.T) {
	var embedded any = hasEmbeddedMutexStruct{}
	if acl.OK.Value(t.Context(), reflect.ValueOf(&embedded).Elem()) {
		t.Errorf("expected interface containing mutex to be disallowed")
	}

	var direct any = mutexStruct{}
	if acl.OK.Value(t.Context(), reflect.ValueOf(&direct).Elem()) {
		t.Errorf("expected interface containing sync.Mutex to be disallowed")
	}
}

func TestTypeShallowDoesNotRejectEnclosingStruct(t *testing.T) {
	type model struct {
		mu  sync.Mutex
		Val int
	}

	typ := reflect.TypeFor[model]()
	if acl.OK.Type(t.Context(), typ) {
		t.Fatal("expected deep Type check to disallow struct with sync.Mutex")
	}
	if !acl.OK.TypeShallow(t.Context(), typ) {
		t.Fatal("expected TypeShallow to allow enclosing struct without checking struct fields")
	}
	if acl.OK.TypeShallow(t.Context(), reflect.TypeFor[*sync.Mutex]()) {
		t.Fatal("expected TypeShallow to still disallow *sync.Mutex directly")
	}
}

func TestCheckFuncDisallowKind(t *testing.T) {
	list := acl.NewAllowList()
	list.Check(acl.CheckDisallowKind[[]int])

	if list.Type(t.Context(), reflect.TypeFor[[]string]()) {
		t.Errorf("expected string slice to be disallowed by kind check")
	}
	if !list.Type(t.Context(), reflect.TypeFor[int]()) {
		t.Errorf("expected int to be allowed")
	}
}

func TestCheckDisallowPkgAndCacheInvalidation(t *testing.T) {
	list := acl.DefaultAllowList()
	typ := reflect.TypeFor[mutexStruct]()

	// Populate shallow cache before adding package check.
	if !list.TypeShallow(t.Context(), typ) {
		t.Fatal("expected mutexStruct to be shallow-allowed before CheckDisallowPkg")
	}

	list.Check(acl.CheckDisallowPkg(typ.PkgPath()))
	if list.TypeShallow(t.Context(), typ) {
		t.Fatal("expected Check to invalidate cache and CheckDisallowPkg to block mutexStruct")
	}
	if !list.TypeShallow(t.Context(), reflect.TypeFor[int]()) {
		t.Fatal("expected built-in int with empty PkgPath to remain allowed")
	}
}

func TestRecursivePointerTypeTerminates(t *testing.T) {
	type recPtr *recPtr

	typ := reflect.TypeFor[recPtr]()
	if !acl.OK.Type(t.Context(), typ) {
		t.Fatal("expected recursive pointer type to terminate and be allowed")
	}
	if !acl.OK.TypeShallow(t.Context(), typ) {
		t.Fatal("expected recursive pointer type to terminate and be shallow-allowed")
	}
}

func TestZeroAllowList(t *testing.T) {
	var zero acl.AllowList
	if !zero.Type(t.Context(), reflect.TypeFor[sync.Mutex]()) {
		t.Fatal("expected zero AllowList to allow all valid types")
	}
	if !zero.TypeShallow(t.Context(), reflect.TypeFor[sync.Mutex]()) {
		t.Fatal("expected zero AllowList to shallow-allow all valid types")
	}
	if !zero.Value(t.Context(), reflect.ValueOf(42)) {
		t.Fatal("expected zero AllowList to allow valid values")
	}
	if zero.Value(t.Context(), reflect.Value{}) {
		t.Fatal("expected zero AllowList to reject invalid reflect.Value")
	}

	zero.Check(acl.CheckDisallowType[int])
	if zero.Type(t.Context(), reflect.TypeFor[int]()) {
		t.Fatal("expected Check on zero AllowList to initialize state and block int")
	}
}

func TestConcurrentAllowListAccess(t *testing.T) {
	list := acl.DefaultAllowList()
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			ctx := context.Background()
			for range 64 {
				_ = list.Type(ctx, reflect.TypeFor[hasEmbeddedMutexStruct]())
				_ = list.TypeShallow(ctx, reflect.TypeFor[*sync.Mutex]())
				var v any = 123
				_ = list.Value(ctx, reflect.ValueOf(&v).Elem())
			}
		})
	}
	wg.Wait()
}

func TestIsAllowedValue_InvalidValue(t *testing.T) {
	var val reflect.Value
	if acl.OK.Value(t.Context(), val) {
		t.Errorf("expected reflect.Invalid to not be allowed")
	}
}

func BenchmarkIsAllowedType_Allowed(b *testing.B) {
	typ := reflect.TypeOf(struct{ A int }{})
	b.ResetTimer()
	for b.Loop() {
		acl.OK.Type(b.Context(), typ)
	}
}

func BenchmarkIsAllowedType_Disallowed(b *testing.B) {
	typ := reflect.TypeOf(sync.Mutex{})
	b.ResetTimer()
	for b.Loop() {
		acl.OK.Type(b.Context(), typ)
	}
}

func BenchmarkIsAllowedType_StructWithMutex(b *testing.B) {
	typ := reflect.TypeOf(hasEmbeddedMutexStruct{})
	b.ResetTimer()
	for b.Loop() {
		if acl.OK.Type(b.Context(), typ) {
			b.Fatal("expected not allowed")
		}
	}
}

func BenchmarkIsAllowedType_PointerDisallowed(b *testing.B) {
	typ := reflect.TypeOf(&sync.Mutex{})
	b.ResetTimer()
	for b.Loop() {
		acl.OK.Type(b.Context(), typ)
	}
}

func BenchmarkIsAllowedValue_Allowed(b *testing.B) {
	val := reflect.ValueOf("benchmark string")
	b.ResetTimer()
	for b.Loop() {
		acl.OK.Value(b.Context(), val)
	}
}

func BenchmarkIsAllowedValue_Disallowed(b *testing.B) {
	val := reflect.ValueOf(sync.Mutex{})
	b.ResetTimer()
	for b.Loop() {
		acl.OK.Value(b.Context(), val)
	}
}

func BenchmarkIsAllowedValue_NestedInterface(b *testing.B) {
	var iface any = &[]map[string]int{{"a": 1}}
	val := reflect.ValueOf(&iface).Elem()
	b.ResetTimer()
	for b.Loop() {
		acl.OK.Value(b.Context(), val)
	}
}

func BenchmarkIsAllowedValue_StructWithMutex(b *testing.B) {
	var iface any = hasEmbeddedMutexStruct{}
	val := reflect.ValueOf(&iface).Elem()
	b.ResetTimer()
	for b.Loop() {
		if acl.OK.Value(b.Context(), val) {
			b.Fatal("expected not allowed")
		}
	}
}
