package embedders_test

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Nigel2392/versatile/embedders"
)

type pointerHook struct {
	contextRoot any
	root        *pointerModel
	parent      *pointerBranch
	field       reflect.StructField
	calls       int
}

func (h *pointerHook) Attach(ctx context.Context, parent *pointerBranch, root *pointerModel, field reflect.StructField) {
	h.contextRoot = embedders.RootContext(ctx).Root
	h.root, h.parent, h.field = root, parent, field
	h.calls++
}

type pointerBranch struct {
	prefix  string
	hook    **pointerHook
	ignored **pointerHook `embedder:"-"`
}

type branchPointer *pointerBranch

type pointerModel struct {
	prefix string
	branch *branchPointer `embedder:"initptr"`
}

type modelPointer *pointerModel
type modelPointerChain *modelPointer
type recursivePointer *recursivePointer

func pointerRegistry(names embedders.Option) *embedders.MethodRegistry[func(context.Context) error] {
	return embedders.Registry[func(context.Context) error](
		names,
		embedders.ContextArg(false),
		embedders.EmbedValue(false, embedders.Ascend[*pointerBranch](1)),
		embedders.EmbedValue(false, embedders.Ascend[*pointerModel](2)),
		embedders.EmbedValue(false, embedders.STRUCT_FIELD),
	)
}

func assertBoundPointer(t *testing.T, reg *embedders.MethodRegistry[func(context.Context) error], obj any, root *pointerModel) *pointerHook {
	t.Helper()
	if root.branch == nil || *root.branch == nil {
		t.Fatal("Call did not allocate the intermediate pointer chain")
	}
	parent := *root.branch
	if parent.hook == nil || *parent.hook == nil || parent.ignored != nil {
		t.Fatal("Call did not allocate only the matching unexported hook")
	}
	h := *parent.hook
	if h.calls != 1 || h.root != root || h.parent != (*pointerBranch)(parent) {
		t.Fatal("Call did not bind the hook to the actual struct instances")
	}
	if h.field.Name != "hook" || h.field.Type != reflect.TypeFor[**pointerHook]() || !slices.Equal(h.field.Index, []int{1}) {
		t.Fatalf("hook field = %s %v %v, want the original field relative to its parent", h.field.Name, h.field.Type, h.field.Index)
	}
	if got := reg.Embedders[*pointerHook](obj); len(got) != 1 || got[0] != h {
		t.Fatalf("Embedders = %v, want only the actual hook %p", got, h)
	}
	return h
}

func TestRegistryCanonicalPointerForms(t *testing.T) {
	reg := pointerRegistry(embedders.Names("Attach"))
	var nilModel *pointerModel
	reg.Register(nilModel)

	for _, obj := range []any{nilModel, pointerModel{}, &pointerModel{}, reflect.ValueOf(nilModel), reflect.ValueOf(pointerModel{})} {
		if got := reg.Count(obj); got != 1 {
			t.Errorf("Count(%T) = %d, want 1 after typed nil registration", obj, got)
		}
	}

	for _, tc := range []struct {
		name string
		view func(*pointerModel) any
	}{
		{"pointer", func(p *pointerModel) any { return p }},
		{"reflected pointer", func(p *pointerModel) any { return reflect.ValueOf(p) }},
		{"addressable reflected struct", func(p *pointerModel) any { return reflect.ValueOf(p).Elem() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := &pointerModel{}
			obj := tc.view(root)
			if got := reg.Embedders[*pointerHook](obj); len(got) != 0 || root.branch != nil {
				t.Fatal("Embedders unexpectedly initialized a nil branch")
			}
			if err := reg.Call(obj, t.Context()); err != nil {
				t.Fatal(err)
			}
			if h := assertBoundPointer(t, reg, obj, root); h.contextRoot != root {
				t.Fatalf("context root = %T %p, want %p", h.contextRoot, h.contextRoot, root)
			}
		})
	}
}

func TestRegistryExplicitPointerShapes(t *testing.T) {
	var discoveries int
	reg := pointerRegistry(embedders.NamesFunc(func(typ reflect.Type) []string {
		if typ == reflect.TypeFor[pointerHook]() {
			discoveries++
		}
		return []string{"Attach"}
	}))
	reg.Register(reflect.TypeFor[pointerModel]())
	for _, tc := range []struct {
		name  string
		shape reflect.Type
		view  func(*pointerModel) any
	}{
		{"double pointer", reflect.TypeFor[**pointerModel](), func(p *pointerModel) any { return &p }},
		{"defined pointer", reflect.TypeFor[modelPointer](), func(p *pointerModel) any { return modelPointer(p) }},
		{"defined pointer chain", reflect.TypeFor[modelPointerChain](), func(p *pointerModel) any {
			named := modelPointer(p)
			return modelPointerChain(&named)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg.Register(tc.shape)
			for _, reflected := range []bool{false, true} {
				root := &pointerModel{}
				obj := tc.view(root)
				if reflected {
					obj = reflect.ValueOf(obj)
				}
				if got := reg.Count(obj); got != 1 {
					t.Fatalf("Count = %d, want 1 for %v (reflected %t)", got, tc.shape, reflected)
				}
				if err := reg.Call(obj, t.Context()); err != nil {
					t.Fatal(err)
				}
				if h := assertBoundPointer(t, reg, obj, root); h.contextRoot != root {
					t.Fatalf("context root = %T %p, want %p (reflected %t)", h.contextRoot, h.contextRoot, root, reflected)
				}
			}
		})
	}
	if discoveries != 1 {
		t.Fatalf("underlying hook discovered %d times, want 1 for all registered pointer shapes", discoveries)
	}
}

func TestRegistryRejectsMissingRootWithoutAllocating(t *testing.T) {
	reg := pointerRegistry(embedders.Names("Attach"))
	reg.Register((*pointerModel)(nil))
	reg.Register((**pointerModel)(nil))
	reg.Register((modelPointer)(nil))
	var root *pointerModel
	for _, tc := range []struct {
		name string
		obj  any
	}{
		{"nil pointer", root},
		{"reflected nil pointer", reflect.ValueOf(root)},
		{"nil inner pointer", &root},
		{"nil defined pointer", modelPointer(nil)},
		{"nonaddressable struct", pointerModel{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := reg.Call(tc.obj, t.Context()); err == nil || !strings.Contains(err.Error(), "non-nil pointer or an addressable struct") {
				t.Fatalf("Call error = %v, want a root addressability error", err)
			}
		})
	}
	if root != nil {
		t.Fatal("Call allocated a missing root")
	}
}

func TestRegistryIgnoresRecursivePointerTypes(t *testing.T) {
	type recursiveModel struct {
		Loop  recursivePointer
		Model pointerModel
	}
	reg := pointerRegistry(embedders.Names("Attach"))
	reg.Register(reflect.TypeFor[recursivePointer]())
	obj := &recursiveModel{}
	reg.Register(obj)
	if got := reg.Count(obj); got != 1 {
		t.Fatalf("Count = %d, want 1 for the other branch", got)
	}
	if err := reg.Call(obj, t.Context()); err != nil {
		t.Fatal(err)
	}
	if obj.Loop != nil {
		t.Fatal("Call allocated a recursive pointer")
	}
	if h := assertBoundPointer(t, reg, obj, &obj.Model); h.contextRoot != obj {
		t.Fatalf("context root = %T %p, want the outer model %p", h.contextRoot, h.contextRoot, obj)
	}
}
