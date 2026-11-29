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
	for _, tc := range []struct {
		name    string
		options []embedders.Option
	}{
		{name: "default"},
		{name: "explicit false", options: []embedders.Option{embedders.OnlyDirectEmbedders(false)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := directFieldsRegistry(tc.options...)
			obj := &directProduct{}
			r.Register(obj)
			if got := r.Count(obj); got != 1 {
				t.Fatalf("Count(product) = %d, want 1", got)
			}
			var fields []string
			if err := r.Call(obj, &fields); err != nil {
				t.Fatal(err)
			}
			if obj.Genre == nil || obj.Genre.Category == nil || obj.Genre.Category.TreeNode == nil {
				t.Fatal("unrestricted discovery did not initialize the full chain")
			}
			if !slices.Equal(fields, []string{"Path", "Depth", "Numchild"}) {
				t.Fatalf("fields = %v, want Path, Depth, Numchild", fields)
			}
		})
	}
}
