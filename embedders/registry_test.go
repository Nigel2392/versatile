package embedders_test

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/Nigel2392/versatile/embedders"
)

type commentFields struct {
	order []string
	root  any
}

type primaryKey interface {
	PK() int
}

type comment struct {
	parent *commentGroup
}

func (c *comment) PK() int { return 1 }

func (c *comment) AddcommentFields(ctx context.Context, fields *commentFields, parent *commentGroup) {
	c.parent = parent
	fields.root = embedders.RootContext(ctx).Root
	fields.order = append(fields.order, "comment")
}

type namedComment struct{}

func (*namedComment) PK() int { return 2 }

func (c *namedComment) AddnamedCommentFields(fields *commentFields, parent *commentGroup, field reflect.StructField) error {
	if got := reflect.ValueOf(parent).Elem().FieldByIndex(field.Index).Addr().UnsafePointer(); got != reflect.ValueOf(c).UnsafePointer() {
		return fmt.Errorf("field index %v did not identify the receiver", field.Index)
	}
	fields.order = append(fields.order, field.Name)
	field.Index[0] = -1 // A callback can edit the descriptor without corrupting the cache.
	return nil
}

type standaloneComment struct{}

func (*standaloneComment) AddstandaloneCommentFields(fields *commentFields) {
	fields.order = append(fields.order, "standalone")
}

type fieldOnlyComment struct{}

func (*fieldOnlyComment) AddfieldOnlyCommentFields(fields *commentFields, field reflect.StructField) {
	fields.order = append(fields.order, field.Name)
}

type commentGroup struct {
	comment
	second     comment
	private    namedComment
	standalone standaloneComment
	fieldOnly  fieldOnlyComment
	ignored    comment `embedder:"-"`
	cycle      *commentGroup
}

type commentArticle struct {
	group commentGroup
}

type commentSignature = func(context.Context, *commentFields) error

func TestRegistryMatchesNestedComments(t *testing.T) {
	r := embedders.Registry[commentSignature](
		embedders.NamesFunc(func(typ reflect.Type) []string {
			return []string{"EmbedderMethod", "Add" + typ.Name() + "Fields"}
		}),
		embedders.ContextArg(true),
		embedders.Arg(false, reflect.TypeFor[*commentFields]()),
		embedders.EmbedValue(true, embedders.Ascend[any](1)),
		embedders.EmbedValue(true, embedders.STRUCT_FIELD),
	)
	r.Register(reflect.TypeFor[*commentArticle]())

	obj := &commentArticle{}
	if got := r.Count(obj); got != 5 {
		t.Fatalf("hook count = %d, want 5", got)
	}
	wantOrder := []string{"comment", "comment", "private", "standalone", "fieldOnly"}
	for range 2 {
		fields := &commentFields{}
		if err := r.Call(reflect.ValueOf(obj).Elem(), t.Context(), fields); err != nil {
			t.Fatal(err)
		}
		if fields.root != obj || obj.group.comment.parent != &obj.group || obj.group.second.parent != &obj.group {
			t.Fatalf("incorrect bindings for root or nested receiver: %+v", fields)
		}
		if !slices.Equal(fields.order, wantOrder) {
			t.Fatalf("call order = %v, want %v", fields.order, wantOrder)
		}
	}

	got := r.Embedders[primaryKey](obj)
	want := []primaryKey{&obj.group.comment, &obj.group.second, &obj.group.private}
	if !slices.Equal(got, want) {
		t.Fatalf("embedder instances = %v, want %v", got, want)
	}
	if !r.Walk(obj, func(depth int, field reflect.StructField) bool {
		if depth == 0 {
			return false
		}
		if field.Name != "comment" || !slices.Equal(field.Index, []int{0, 0}) {
			t.Fatalf("first nested field = %s %v", field.Name, field.Index)
		}
		return true
	}) {
		t.Fatal("Walk did not stop when requested")
	}
}

type ancestorLeaf struct {
	root *ancestorRoot
}

func (l *ancestorLeaf) Attach(_ any, root *ancestorRoot) {
	l.root = root
}

type ancestorBranch struct {
	leaf *ancestorLeaf
}

type ancestorRoot struct {
	branch *ancestorBranch `embedder:"initptr"`
}

func TestRegistryRequiredAncestorAndCallerArguments(t *testing.T) {
	r := embedders.Registry[func(string, any)](
		embedders.Names("Attach"),
		embedders.Arg(true, reflect.TypeFor[string]()),
		embedders.Arg(false, reflect.TypeFor[any]()),
		embedders.EmbedValue(false, embedders.Ascend[*ancestorRoot](2)),
	)
	obj := &ancestorRoot{}
	r.Register(obj)
	if got := r.Count(obj); got != 1 {
		t.Fatalf("hook count = %d, want 1", got)
	}
	if got := r.Embedders[*ancestorLeaf](obj); len(got) != 0 || obj.branch != nil {
		t.Fatalf("listing embedders initialized a nil branch: %v", got)
	}
	if err := r.Call(obj, nil); err == nil {
		t.Fatal("Call accepted a missing optional hook argument")
	}
	if err := r.Call(obj, 1, nil); err == nil {
		t.Fatal("Call accepted a caller argument with the wrong type")
	}
	if err := r.Call(obj, "", nil); err != nil {
		t.Fatal(err)
	}
	if obj.branch.leaf.root != obj {
		t.Fatal("hook received the wrong ancestor")
	}
	if got := r.Embedders[*ancestorLeaf](obj); len(got) != 1 || got[0] != obj.branch.leaf {
		t.Fatalf("embedder instances = %v, want %p", got, obj.branch.leaf)
	}
}

func TestRegistryCachesEmptyDiscovery(t *testing.T) {
	type plain struct{ i int }
	var namesCalls int
	r := embedders.Registry[func()](
		embedders.NamesFunc(func(typ reflect.Type) []string {
			namesCalls++
			return []string{"Hook"}
		}),
	)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			r.Register((*plain)(nil))
			obj := &plain{}
			if err := r.Call(obj); err != nil || r.Count(obj) != 0 {
				t.Errorf("unexpected hook for %T: %v", obj, err)
			}
		})
	}
	wg.Wait()
	if namesCalls != 1 {
		t.Fatalf("method names looked up %d times, want 1", namesCalls)
	}
}
