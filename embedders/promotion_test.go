package embedders_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/Nigel2392/versatile/embedders"
)

type promotedVisit struct {
	parents *[]any
}

func (v *promotedVisit) Visit(out *[]string, owner any) {
	*out = append(*out, "leaf")
	if v.parents != nil {
		*v.parents = append(*v.parents, owner)
	}
}

type implicitVisitor struct{ *promotedVisit }

type overridingVisitor struct{ promotedVisit }

func (*overridingVisitor) Visit(out *[]string, _ any) {
	*out = append(*out, "override")
}

type differentVisitor struct{ promotedVisit }

func (*differentVisitor) Visit(out *[]string) {
	*out = append(*out, "different")
}

type disabledVisitor struct {
	*promotedVisit `embedder:"-"`
}

type visitingInterface interface {
	Visit(*[]string, any)
}

type interfaceVisitor struct{ visitingInterface }

type visitors struct {
	implicit  implicitVisitor
	override  overridingVisitor
	different differentVisitor
	disabled  disabledVisitor
	iface     interfaceVisitor
}

func TestAnonymousMethodResolution(t *testing.T) {
	for _, tc := range []struct {
		name     string
		explicit bool
		want     []string
	}{
		{"follow anonymous fields", false, []string{"leaf", "leaf", "different", "leaf"}},
		{"select explicit override", true, []string{"leaf", "override", "leaf", "different", "leaf"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := []embedders.Option{
				embedders.Names("Visit"),
				embedders.Arg(false, reflect.TypeFor[*[]string]()),
				embedders.EmbedValue(true, embedders.Ascend[any](1)),
			}
			if tc.explicit {
				options = append(options, embedders.PreferMethod[*overridingVisitor]("Visit"))
			}
			r := embedders.Registry[func(*[]string)](options...)
			var leafParents []any
			obj := &visitors{
				override:  overridingVisitor{promotedVisit{parents: &leafParents}},
				different: differentVisitor{promotedVisit{parents: &leafParents}},
			}
			r.Register(obj)
			if count := r.Count(obj); count != len(tc.want) {
				t.Fatalf("hook count = %d, want %d", count, len(tc.want))
			}
			var got []string
			if err := r.Call(obj, &got); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("hook calls = %v, want %v", got, tc.want)
			}
			if obj.implicit.promotedVisit == nil || obj.disabled.promotedVisit != nil {
				t.Fatal("Call did not respect the enabled and disabled pointer paths")
			}
			if want := []any{&obj.override, &obj.different}; !slices.Equal(leafParents, want) {
				t.Fatalf("embedded hook parents = %v, want %v", leafParents, want)
			}
		})
	}
}
