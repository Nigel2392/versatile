package embedders_test

import (
	"context"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/Nigel2392/versatile/acl"
	"github.com/Nigel2392/versatile/embedders"
)

type aclMapElement[V any] struct {
	next  *aclMapElement[V]
	Value V
}

type aclOrderedMapIface interface {
	isOrderedMap()
}

type aclOrderedMap[K comparable, V any] struct {
	kv   map[K]V
	root aclMapElement[V]
}

func newACLOrderedMap[K comparable, V any]() *aclOrderedMap[K, V] {
	return &aclOrderedMap[K, V]{kv: make(map[K]V)}
}

func (m *aclOrderedMap[K, V]) isOrderedMap() {}

func (m *aclOrderedMap[K, V]) Set(k K, v V) {
	m.kv[k] = v
	m.root.next = &aclMapElement[V]{Value: v}
}

type aclParentInfo struct {
	Parent any
}

type aclQuerySet[T any] struct {
	Owner any
}

type aclSetupHook struct {
	calls int
}

func (h *aclSetupHook) SetupEmbedded() {
	h.calls++
}

type aclChildModel struct {
	aclSetupHook
	ParentFK *aclChildModel
}

type aclBoundaryRevFK[T any] struct {
	Parent          *aclParentInfo
	relations       *aclOrderedMap[any, T]
	relatedQuerySet *aclQuerySet[T]
	binds           int
}

func (r *aclBoundaryRevFK[T]) EmbedderBoundary() {}

func (r *aclBoundaryRevFK[T]) BindToModel() {
	r.binds++
}

func (r *aclBoundaryRevFK[T]) SetValues(key any, val T) {
	if r.relations == nil {
		r.relations = newACLOrderedMap[any, T]()
	}
	r.relations.Set(key, val)
}

type aclBoundaryO2O[T1, T2 any] struct {
	Parent          *aclParentInfo
	Object          T1
	ThroughObject   T2
	relatedQuerySet *aclQuerySet[T1]
	binds           int
}

func (r aclBoundaryO2O[T1, T2]) EmbedderBoundary() {}

func (r *aclBoundaryO2O[T1, T2]) BindToModel() {
	r.binds++
}

func TestBoundaryStopsSubfieldTraversalWhileKeepingOwnHook(t *testing.T) {
	type cartModel struct {
		aclSetupHook
		Items aclBoundaryRevFK[*aclChildModel]
		Link  aclBoundaryO2O[*aclChildModel, *aclChildModel]
	}

	setupReg := embedders.Registry[func()](embedders.Names("SetupEmbedded"))
	bindReg := embedders.Registry[func()](embedders.Names("BindToModel"))

	cart := &cartModel{}
	setupReg.Register(cart)
	bindReg.Register(cart)

	if got := setupReg.Count(cart); got != 1 {
		t.Fatalf("SetupEmbedded Count = %d, want 1", got)
	}
	var walked []string
	setupReg.Walk(cart, func(_ int, field reflect.StructField) bool {
		walked = append(walked, field.Name)
		return false
	})
	if !slices.Equal(walked, []string{"aclSetupHook"}) {
		t.Fatalf("SetupEmbedded Walk = %v, want [aclSetupHook]", walked)
	}
	if err := setupReg.Call(cart); err != nil {
		t.Fatal(err)
	}
	if cart.calls != 1 {
		t.Fatalf("cart.calls = %d, want 1", cart.calls)
	}
	if cart.Items.Parent != nil || cart.Items.relations != nil || cart.Items.relatedQuerySet != nil {
		t.Fatalf("SetupEmbedded initialized boundary RevFK subfields: %+v", cart.Items)
	}
	if cart.Link.Parent != nil || cart.Link.Object != nil || cart.Link.ThroughObject != nil || cart.Link.relatedQuerySet != nil {
		t.Fatalf("SetupEmbedded initialized boundary O2O subfields: %+v", cart.Link)
	}

	// Ensure SetValues still sees relations == nil and initializes the map properly.
	child := &aclChildModel{}
	cart.Items.SetValues("k1", child)
	cart.Link.Object = &aclChildModel{}
	if err := setupReg.Call(cart); err != nil {
		t.Fatal(err)
	}
	if child.calls != 0 || cart.Link.Object.calls != 0 {
		t.Fatalf("SetupEmbedded crossed Boundary into child models: child=%d link=%d", child.calls, cart.Link.Object.calls)
	}

	// BindToModel still discovers and calls the hooks on the boundary structs themselves.
	cart2 := &cartModel{}
	if got := bindReg.Count(cart2); got != 2 {
		t.Fatalf("BindToModel Count = %d, want 2", got)
	}
	if err := bindReg.Call(cart2); err != nil {
		t.Fatal(err)
	}
	if cart2.Items.binds != 1 || cart2.Link.binds != 1 {
		t.Fatalf("BindToModel binds = (%d, %d), want (1, 1)", cart2.Items.binds, cart2.Link.binds)
	}
	if cart2.Items.relations != nil || cart2.Link.Object != nil || cart2.Link.ThroughObject != nil {
		t.Fatalf("BindToModel initialized boundary subfields")
	}
}

type mutexWithHook struct {
	mu    sync.Mutex
	calls int
}

func (m *mutexWithHook) SetupEmbedded() {
	m.calls++
}

func TestDefaultACLSkipsSyncPrimitives(t *testing.T) {
	type model struct {
		Mu      sync.Mutex
		PtrMu   *sync.Mutex
		WG      sync.WaitGroup
		Locked  *mutexWithHook
		Working aclSetupHook
	}

	r := embedders.Registry[func()](embedders.Names("SetupEmbedded"))
	obj := &model{}
	r.Register(obj)

	// Locked implements sync.Locker via mutexWithHook? No, sync.Mutex is a field on mutexWithHook,
	// so Locked itself is shallow-allowed, while Mu, PtrMu (implements sync.Locker), and WG (sync.WaitGroup) are blocked.
	if got := r.Count(obj); got != 2 {
		t.Fatalf("Count = %d, want 2 (Locked and Working)", got)
	}
	if err := r.Call(obj); err != nil {
		t.Fatal(err)
	}
	if obj.PtrMu != nil {
		t.Fatal("default ACL initialized *sync.Mutex")
	}
	if obj.Locked == nil || obj.Locked.calls != 1 || obj.Working.calls != 1 {
		t.Fatalf("sibling embedders did not run: Locked=%v Working=%+v", obj.Locked, obj.Working)
	}

	// A type whose pointer implements sync.Locker directly is skipped even if it has a matching hook.
	type directLocker struct {
		sync.Mutex
		calls int
	}
	type lockerModel struct {
		Direct  *directLocker
		Working aclSetupHook
	}
	lm := &lockerModel{}
	r.Register(lm)
	if got := r.Count(lm); got != 1 {
		t.Fatalf("lockerModel Count = %d, want 1", got)
	}
	if err := r.Call(lm); err != nil {
		t.Fatal(err)
	}
	if lm.Direct != nil || lm.Working.calls != 1 {
		t.Fatalf("directLocker was initialized or Working failed: Direct=%v Working=%+v", lm.Direct, lm.Working)
	}
}

type aclUnboundedRevFK[T any] struct {
	Parent          *aclParentInfo
	relations       *aclOrderedMap[any, T]
	relatedQuerySet *aclQuerySet[T]
	binds           int
}

func (r *aclUnboundedRevFK[T]) BindToModel() {
	r.binds++
}

func (r *aclUnboundedRevFK[T]) SetValues(key any, val T) {
	if r.relations == nil {
		r.relations = newACLOrderedMap[any, T]()
	}
	r.relations.Set(key, val)
}

func TestCustomACLOptionExcludesMapWithoutTagsOrBoundary(t *testing.T) {
	type model struct {
		aclSetupHook
		Items aclUnboundedRevFK[*aclChildModel]
	}

	list := acl.DefaultAllowList()
	list.Check(acl.CheckDisallowIface[aclOrderedMapIface])
	list.Check(func(_ context.Context, t reflect.Type) bool {
		return t == reflect.TypeFor[aclQuerySet[*aclChildModel]]()
	})

	scopedSetup := embedders.Registry[func()](
		embedders.Names("SetupEmbedded"),
		embedders.ACL(list),
	)
	defaultSetup := embedders.Registry[func()](embedders.Names("SetupEmbedded"))

	obj := &model{}
	scopedSetup.Register(obj)
	defaultSetup.Register(obj)

	if got := scopedSetup.Count(obj); got != 1 {
		t.Fatalf("scopedSetup Count = %d, want 1", got)
	}
	if err := scopedSetup.Call(obj); err != nil {
		t.Fatal(err)
	}
	if obj.calls != 1 || obj.Items.relations != nil || obj.Items.relatedQuerySet != nil {
		t.Fatalf("scopedSetup touched excluded subfields: %+v", obj)
	}

	// Ensure SetValues succeeds without panicking.
	obj.Items.SetValues("k", &aclChildModel{})

	// Verify ACL option did not mutate embedders.OK on the default registry.
	obj2 := &model{}
	if got := defaultSetup.Count(obj2); got != 2 {
		t.Fatalf("defaultSetup Count = %d, want 2 (embedders.OK unaffected)", got)
	}
}

func TestIndirectPointerWrappersStillDiscoverAndInitialize(t *testing.T) {
	type namedWrapper struct {
		inner aclSetupHook
	}
	type pointerWrapper struct {
		inner *aclSetupHook
	}
	type deepRoot struct {
		Direct    *namedWrapper
		Indirect  *pointerWrapper
		Anonymous struct{ *aclSetupHook }
	}

	r := embedders.Registry[func()](embedders.Names("SetupEmbedded"))
	obj := &deepRoot{}
	r.Register(obj)

	if got := r.Count(obj); got != 3 {
		t.Fatalf("deepRoot Count = %d, want 3", got)
	}
	if err := r.Call(obj); err != nil {
		t.Fatal(err)
	}
	if obj.Direct == nil || obj.Direct.inner.calls != 1 {
		t.Fatalf("Direct wrapper not initialized/called: %+v", obj.Direct)
	}
	if obj.Indirect == nil || obj.Indirect.inner == nil || obj.Indirect.inner.calls != 1 {
		t.Fatalf("Indirect wrapper not initialized/called: %+v", obj.Indirect)
	}
	if obj.Anonymous.aclSetupHook == nil || obj.Anonymous.aclSetupHook.calls != 1 {
		t.Fatalf("Anonymous pointer embedder not initialized/called: %+v", obj.Anonymous)
	}
}
