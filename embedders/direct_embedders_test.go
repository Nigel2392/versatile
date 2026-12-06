package embedders_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/Nigel2392/versatile/embedders"
)

type directTreeNode struct {
	owner any
	calls int
}

func (n *directTreeNode) PublishFields(owner any, fields *[]string) {
	n.owner = owner
	n.calls++
	*fields = append(*fields, "Path", "Depth", "Numchild")
}

type directCategory struct {
	TreeNode *directTreeNode `embedder:"initptr"`
}

type directGenre struct {
	Category *directCategory
}

type directProduct struct {
	Genre *directGenre
}

func directFieldsRegistry(options ...embedders.Option) *embedders.MethodRegistry[func(*[]string)] {
	return embedders.Registry[func(*[]string)](append([]embedders.Option{
		embedders.Names("PublishFields"),
		embedders.EmbedValue(false, embedders.Ascend[any](1)),
		embedders.Arg(false, reflect.TypeFor[*[]string]()),
	}, options...)...)
}

func TestOnlyDirectEmbeddersBlocksRelationships(t *testing.T) {
	r := directFieldsRegistry(embedders.OnlyDirectEmbedders(true))
	category := &directCategory{}
	product := &directProduct{}
	genre := &directGenre{}
	for _, model := range []any{category, genre, product} {
		r.Register(model)
	}

	for _, model := range []any{genre, product} {
		if got := r.Count(model); got != 0 {
			t.Fatalf("Count(%T) = %d, want 0", model, got)
		}
		if got := r.Collect(model); len(got) != 0 {
			t.Fatalf("Collect(%T) returned %d hooks, want 0", model, len(got))
		}
		r.Walk(model, func(_ int, field reflect.StructField) bool {
			t.Fatalf("Walk(%T) reached unrelated field %s", model, field.Name)
			return true
		})
	}

	var fields []string
	for _, model := range []any{product, genre} {
		if err := r.Call(model, &fields); err != nil {
			t.Fatal(err)
		}
	}
	if product.Genre != nil || genre.Category != nil || len(fields) != 0 {
		t.Fatalf("calling unrelated models initialized relationships or published fields: %v", fields)
	}

	if got := r.Count(category); got != 1 {
		t.Fatalf("Count(category) = %d, want 1", got)
	}
	if err := r.Call(category, &fields); err != nil {
		t.Fatal(err)
	}
	if category.TreeNode == nil || category.TreeNode.owner != category || category.TreeNode.calls != 1 {
		t.Fatalf("category's tagged hook was not allocated and bound: %+v", category.TreeNode)
	}
	if !slices.Equal(fields, []string{"Path", "Depth", "Numchild"}) {
		t.Fatalf("category fields = %v, want Path, Depth, Numchild", fields)
	}

	product.Genre = genre
	genre.Category = category
	fields = nil
	for _, model := range []any{product, genre} {
		if err := r.Call(model, &fields); err != nil {
			t.Fatal(err)
		}
		if got := r.Embedders[*directTreeNode](model); len(got) != 0 {
			t.Fatalf("Embedders(%T) returned %d hooks through a populated relationship", model, len(got))
		}
	}
	if category.TreeNode.calls != 1 || len(fields) != 0 {
		t.Fatalf("populated relationships ran the category hook: calls = %d, fields = %v", category.TreeNode.calls, fields)
	}
}

func TestOnlyDirectEmbeddersChecksEachPointerField(t *testing.T) {
	type valueBranch struct {
		TreeNode directTreeNode
	}
	type pointerBranch struct {
		TreeNode *directTreeNode
	}
	type anonymousBranch struct {
		*directTreeNode
	}
	type model struct {
		Value       valueBranch
		Tagged      *valueBranch `embedder:"initptr"`
		Blocked     *valueBranch
		BlockedLeaf *pointerBranch  `embedder:"initptr"`
		Ignored     *directCategory `embedder:"-"`
		Anonymous   anonymousBranch
	}

	r := directFieldsRegistry(embedders.OnlyDirectEmbedders(true))
	obj := &model{}
	r.Register(obj)
	if got := r.Count(obj); got != 2 {
		t.Fatalf("Count = %d, want one hook each under Value and Tagged", got)
	}
	var fields []string
	if err := r.Call(obj, &fields); err != nil {
		t.Fatal(err)
	}
	if obj.Value.TreeNode.owner != &obj.Value || obj.Tagged == nil || obj.Tagged.TreeNode.owner != obj.Tagged {
		t.Fatalf("value and tagged branches did not run their hooks: %+v", obj)
	}
	if obj.Blocked != nil || obj.BlockedLeaf != nil || obj.Ignored != nil || obj.Anonymous.directTreeNode != nil {
		t.Fatalf("a blocked branch was allocated: %+v", obj)
	}
}

func TestOnlyDirectEmbeddersPreservesUnrestrictedDiscovery(t *testing.T) {
	type pointerBranch struct {
		TreeNode *directTreeNode
	}
	type anonymousBranch struct {
		*directTreeNode
	}
	type directEmbedderModel struct {
		Direct      *directTreeNode
		Anonymous   anonymousBranch
		BlockedLeaf *pointerBranch `embedder:"initptr"`
	}
	type taggedCategory struct {
		TreeNode *directTreeNode
	}
	type taggedGenre struct {
		Category *taggedCategory `embedder:"initptr"`
	}
	type taggedProduct struct {
		Genre *taggedGenre `embedder:"initptr"`
	}

	for _, tc := range []struct {
		name    string
		options []embedders.Option
	}{
		{name: "default"},
		{name: "explicit false", options: []embedders.Option{embedders.OnlyDirectEmbedders(false)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := directFieldsRegistry(tc.options...)

			// Untagged pointers to non-embedders are never traversed or initialized.
			product := &directProduct{}
			genre := &directGenre{}
			category := &directCategory{}
			for _, m := range []any{product, genre, category} {
				r.Register(m)
			}
			for _, m := range []any{product, genre} {
				if got := r.Count(m); got != 0 {
					t.Fatalf("Count(%T) = %d, want 0", m, got)
				}
			}
			var fields []string
			if err := r.Call(product, &fields); err != nil {
				t.Fatal(err)
			}
			if err := r.Call(genre, &fields); err != nil {
				t.Fatal(err)
			}
			if product.Genre != nil || genre.Category != nil || len(fields) != 0 {
				t.Fatalf("untagged non-embedder pointer was initialized or invoked: fields=%v", fields)
			}

			product.Genre = genre
			genre.Category = category
			if err := r.Call(product, &fields); err != nil {
				t.Fatal(err)
			}
			if category.TreeNode != nil || len(fields) != 0 {
				t.Fatalf("populated untagged non-embedder relationship ran child hooks: fields=%v", fields)
			}

			// Untagged pointers whose dereferenced type itself has a matching hook ARE followed.
			direct := &directEmbedderModel{}
			r.Register(direct)
			if got := r.Count(direct); got != 3 {
				t.Fatalf("Count(directEmbedderModel) = %d, want 3", got)
			}
			if err := r.Call(direct, &fields); err != nil {
				t.Fatal(err)
			}
			if direct.Direct == nil || direct.Anonymous.directTreeNode == nil || direct.BlockedLeaf == nil || direct.BlockedLeaf.TreeNode == nil {
				t.Fatalf("default discovery did not initialize pointer embedders: %+v", direct)
			}
			if len(fields) != 9 {
				t.Fatalf("len(fields) = %d, want 9", len(fields))
			}

			// Explicit embedder:"initptr" chains through non-embedders ARE followed.
			tagged := &taggedProduct{}
			r.Register(tagged)
			if got := r.Count(tagged); got != 1 {
				t.Fatalf("Count(taggedProduct) = %d, want 1", got)
			}
			fields = nil
			if err := r.Call(tagged, &fields); err != nil {
				t.Fatal(err)
			}
			if tagged.Genre == nil || tagged.Genre.Category == nil || tagged.Genre.Category.TreeNode == nil {
				t.Fatal("initptr chain did not initialize the full chain")
			}
			if !slices.Equal(fields, []string{"Path", "Depth", "Numchild"}) {
				t.Fatalf("fields = %v, want Path, Depth, Numchild", fields)
			}
		})
	}
}

type testMapElement[V any] struct {
	next  *testMapElement[V]
	Value V
}

type testOrderedMap[K comparable, V any] struct {
	kv   map[K]V
	root testMapElement[V]
}

func newTestOrderedMap[K comparable, V any]() *testOrderedMap[K, V] {
	return &testOrderedMap[K, V]{kv: make(map[K]V)}
}

func (m *testOrderedMap[K, V]) Set(k K, v V) {
	// Simulates orderedmap.OrderedMap: panics with "assignment to entry in nil map" if zero-allocated.
	m.kv[k] = v
	m.root.next = &testMapElement[V]{Value: v}
}

type testParentInfo struct {
	Parent any
}

type testQuerySet[T any] struct {
	Owner any
}

type baseModelEmbedder struct {
	setupCalls int
}

func (b *baseModelEmbedder) SetupEmbedded() {
	b.setupCalls++
}

type testRelFK[T any] struct {
	Parent *testParentInfo
	Object T
	binds  int
}

func (r *testRelFK[T]) BindToModel() {
	r.binds++
}

type testRelRevFK[T any] struct {
	Parent          *testParentInfo
	relations       *testOrderedMap[any, T]
	relatedQuerySet *testQuerySet[T]
	binds           int
}

func (r *testRelRevFK[T]) BindToModel() {
	r.binds++
}

func (r *testRelRevFK[T]) SetValues(key any, val T) {
	if r.relations == nil {
		r.relations = newTestOrderedMap[any, T]()
	}
	r.relations.Set(key, val)
}

type testRelO2O[T1, T2 any] struct {
	Parent          *testParentInfo
	Object          T1
	ThroughObject   T2
	relatedQuerySet *testQuerySet[T1]
	binds           int
}

func (r *testRelO2O[T1, T2]) BindToModel() {
	r.binds++
}

type childModel struct {
	baseModelEmbedder
	ParentFK testRelFK[*childModel]
}

type cartModel struct {
	baseModelEmbedder
	Items     testRelRevFK[*childModel]
	Link      testRelO2O[*childModel, *childModel]
	Other     *childModel
	Bypassed  struct{ Inner baseModelEmbedder }
	Untouched struct {
		Name string
		Map  *testOrderedMap[string, *childModel]
	}
	EmptyInitPtr *struct{ Name string } `embedder:"initptr"`
}

func TestRegistryNeverTouchesNonEmbedderPointersOrSubfields(t *testing.T) {
	setupReg := embedders.Registry[func()](embedders.Names("SetupEmbedded"))
	bindReg := embedders.Registry[func()](embedders.Names("BindToModel"))

	cart := &cartModel{}
	setupReg.Register(cart)
	bindReg.Register(cart)

	// SetupEmbedded: only cart.baseModelEmbedder and cart.Bypassed.Inner should be registered.
	if got := setupReg.Count(cart); got != 2 {
		t.Fatalf("SetupEmbedded Count = %d, want 2", got)
	}
	var walked []string
	setupReg.Walk(cart, func(_ int, field reflect.StructField) bool {
		walked = append(walked, field.Name)
		return false
	})
	if !slices.Equal(walked, []string{"baseModelEmbedder", "Bypassed", "Inner"}) {
		t.Fatalf("SetupEmbedded Walk = %v, want [baseModelEmbedder Bypassed Inner]", walked)
	}

	if err := setupReg.Call(cart); err != nil {
		t.Fatal(err)
	}
	if cart.setupCalls != 1 || cart.Bypassed.Inner.setupCalls != 1 {
		t.Fatalf("SetupEmbedded calls = (%d, %d), want (1, 1)", cart.setupCalls, cart.Bypassed.Inner.setupCalls)
	}
	if cart.Items.Parent != nil || cart.Items.relations != nil || cart.Items.relatedQuerySet != nil {
		t.Fatalf("SetupEmbedded initialized RelRevFK pointer subfields: %+v", cart.Items)
	}
	if cart.Link.Parent != nil || cart.Link.Object != nil || cart.Link.ThroughObject != nil || cart.Link.relatedQuerySet != nil {
		t.Fatalf("SetupEmbedded initialized RelO2O pointer subfields: %+v", cart.Link)
	}
	if cart.Other != nil || cart.Untouched.Map != nil || cart.EmptyInitPtr != nil {
		t.Fatalf("SetupEmbedded initialized untagged or empty pointer fields: Other=%v Map=%v EmptyInitPtr=%v", cart.Other, cart.Untouched.Map, cart.EmptyInitPtr)
	}

	// Because cart.Items.relations remained nil, SetValues initializes the map properly without panicking.
	child := &childModel{}
	cart.Items.SetValues("k1", child)
	cart.Other = &childModel{}
	if err := setupReg.Call(cart); err != nil {
		t.Fatal(err)
	}
	if child.setupCalls != 0 || cart.Other.setupCalls != 0 {
		t.Fatalf("SetupEmbedded ran on child models behind non-embedder pointers: child=%d other=%d", child.setupCalls, cart.Other.setupCalls)
	}

	// BindToModel: only cart.Items and cart.Link should be registered.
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
	if cart2.Items.Parent != nil || cart2.Items.relations != nil || cart2.Items.relatedQuerySet != nil {
		t.Fatalf("BindToModel initialized RelRevFK pointer subfields: %+v", cart2.Items)
	}
	if cart2.Link.Parent != nil || cart2.Link.Object != nil || cart2.Link.ThroughObject != nil || cart2.Link.relatedQuerySet != nil {
		t.Fatalf("BindToModel initialized RelO2O pointer subfields: %+v", cart2.Link)
	}
	if cart2.Other != nil || cart2.Untouched.Map != nil || cart2.EmptyInitPtr != nil {
		t.Fatalf("BindToModel initialized unrelated pointer fields")
	}

	// Even when Link.Object is populated, BindToModel on cart2 must not descend into Link.Object.ParentFK.
	linkedChild := &childModel{}
	cart2.Link.Object = linkedChild
	if err := bindReg.Call(cart2); err != nil {
		t.Fatal(err)
	}
	if linkedChild.ParentFK.binds != 0 {
		t.Fatalf("BindToModel descended into non-embedder pointer subfield Link.Object: ParentFK.binds=%d", linkedChild.ParentFK.binds)
	}
}
