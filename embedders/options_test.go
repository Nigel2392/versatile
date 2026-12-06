package embedders_test

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Nigel2392/versatile/embedders"
)

type nameHook struct {
	called string
}

func (h *nameHook) Primary(value string)  { h.called = "primary " + value }
func (h *nameHook) Fallback(value string) { h.called = "fallback " + value }
func (h *nameHook) WrongType(int)         { h.called = "wrong type" }
func (h *nameHook) WrongArity()           { h.called = "wrong arity" }

func TestOptionsMethodNamePriority(t *testing.T) {
	type model struct{ hook *nameHook }
	names := []string{"Primary", "Fallback"}
	fixedNames := embedders.Names(names...)
	names[0] = "Fallback"

	var lookedUp []reflect.Type
	typeNames := embedders.NamesFunc(func(typ reflect.Type) []string {
		lookedUp = append(lookedUp, typ)
		return []string{"WrongType", "WrongArity", "Fallback"}
	})
	tests := []struct {
		name string
		opt  embedders.Option
		want string
	}{
		{"first match", fixedNames, "primary data"},
		{"reversed names", embedders.Names("Fallback", "Primary"), "fallback data"},
		{"missing method", embedders.Names("Missing", "Fallback"), "fallback data"},
		{"mismatched methods", typeNames, "fallback data"},
		{"no match", embedders.Names("WrongType", "WrongArity"), ""},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r := embedders.Registry[func(string)](test.opt, embedders.Arg(false, reflect.TypeFor[string]()))
			obj := &model{}
			r.Register(obj)
			if err := r.Call(obj, "data"); err != nil {
				t.Fatal(err)
			}
			if test.want == "" {
				if obj.hook != nil || r.Count(obj) != 0 {
					t.Fatalf("mismatched hook was registered: %+v", obj.hook)
				}
				return
			}
			if obj.hook == nil || obj.hook.called != test.want || r.Count(obj) != 1 {
				t.Fatalf("hook = %+v, count = %d, want %q and count 1", obj.hook, r.Count(obj), test.want)
			}
		})
	}
	if !slices.Contains(lookedUp, reflect.TypeFor[nameHook]()) || slices.Contains(lookedUp, reflect.TypeFor[*nameHook]()) {
		t.Fatalf("NamesFunc received %v, want the dereferenced field type", lookedUp)
	}
}

type argumentHook struct {
	calls   int
	label   string
	pointer *bool
	payload any
	ctx     context.Context
}

func (h *argumentHook) Capture(label string, pointer *bool, payload any, ctx context.Context) {
	h.calls++
	h.label, h.pointer, h.payload, h.ctx = label, pointer, payload, ctx
}

func (h *argumentHook) Minimal(label string, payload any) {
	h.calls++
	h.label, h.payload = label, payload
}

func TestOptionsCallArguments(t *testing.T) {
	type model struct{ hook argumentHook }
	type plain struct{}

	r := embedders.Registry[func(string, *bool, any, context.Context)](
		embedders.Names("Capture"),
		embedders.Arg(false, reflect.TypeFor[string]()),
		embedders.Arg(true, reflect.TypeFor[*bool]()),
		embedders.Arg(false, reflect.TypeFor[any]()),
		embedders.ContextArg(true),
	)
	obj := &model{}
	r.Register(obj)
	r.Register(&plain{})

	t.Run("arity without hooks", func(t *testing.T) {
		for _, obj := range []any{nil, &plain{}} {
			if err := r.Call(obj, "label", nil, nil); err == nil {
				t.Fatalf("Call(%T) accepted too few arguments", obj)
			}
			if err := r.Call(obj, "label", nil, nil, nil, nil); err == nil {
				t.Fatalf("Call(%T) accepted too many arguments", obj)
			}
			if err := r.Call(obj, "label", nil, nil, nil); err != nil {
				t.Fatal(err)
			}
		}
	})

	t.Run("invalid argument prevents invocation", func(t *testing.T) {
		type labelType string
		tests := []struct {
			name string
			args []any
			want string
		}{
			{"nil string", []any{nil, nil, nil, nil}, "argument 1"},
			{"defined string type", []any{labelType("label"), nil, nil, nil}, "argument 1"},
			{"wrong pointer type", []any{"label", new(int), nil, nil}, "argument 2"},
			{"wrong context type", []any{"label", nil, nil, 42}, "argument 4"},
		}
		for _, test := range tests {
			t.Run(test.name, func(t *testing.T) {
				if err := r.Call(obj, test.args...); err == nil || !strings.Contains(err.Error(), test.want) {
					t.Fatalf("Call error = %v, want %q", err, test.want)
				}
				if obj.hook.calls != 0 {
					t.Fatalf("invalid arguments invoked hook %d times", obj.hook.calls)
				}
			})
		}
	})

	t.Run("untyped nils", func(t *testing.T) {
		obj := &model{}
		if err := r.Call(obj, "label", nil, nil, nil); err != nil {
			t.Fatal(err)
		}
		if obj.hook.calls != 1 || obj.hook.label != "label" || obj.hook.pointer != nil || obj.hook.payload != nil {
			t.Fatalf("hook received %+v", obj.hook)
		}
		if root := embedders.RootContext(obj.hook.ctx); root == nil || root.Root != obj {
			t.Fatalf("root context = %+v, want %p", root, obj)
		}
	})

	t.Run("typed nil remains in interface", func(t *testing.T) {
		obj := &model{}
		var payload *int
		pointer := new(bool)
		if err := r.Call(obj, "label", pointer, payload, t.Context()); err != nil {
			t.Fatal(err)
		}
		got, ok := obj.hook.payload.(*int)
		if obj.hook.calls != 1 || obj.hook.pointer != pointer || !ok || got != nil {
			t.Fatalf("hook received %+v", obj.hook)
		}
	})
}

func TestOptionsOptionalParameter(t *testing.T) {
	type model struct{ hook argumentHook }
	for _, optional := range []bool{true, false} {
		t.Run(fmt.Sprintf("optional=%t", optional), func(t *testing.T) {
			r := embedders.Registry[func(string, *bool, any)](
				embedders.Names("Minimal"),
				embedders.Arg(false, reflect.TypeFor[string]()),
				embedders.Arg(optional, reflect.TypeFor[*bool]()),
				embedders.Arg(false, reflect.TypeFor[any]()),
			)
			obj := &model{}
			r.Register(obj)
			if err := r.Call(obj, "label", "payload"); err == nil {
				t.Fatal("Call accepted an omitted argument")
			}
			if err := r.Call(obj, "label", new(bool), "payload"); err != nil {
				t.Fatal(err)
			}
			if optional {
				if r.Count(obj) != 1 || obj.hook.calls != 1 || obj.hook.payload != "payload" {
					t.Fatalf("hook received %+v after skipping an optional parameter", obj.hook)
				}
			} else if r.Count(obj) != 0 || obj.hook.calls != 0 {
				t.Fatalf("hook matched despite omitting a required parameter: %+v", obj.hook)
			}
		})
	}
}

func TestOptionsInvalidConfiguration(t *testing.T) {
	names := embedders.Names("Hook")
	stringArg := embedders.Arg(false, reflect.TypeFor[string]())
	tests := []struct {
		name string
		run  func()
		want string
	}{
		{"non-function", func() { embedders.Registry[int](names) }, "registry signature"},
		{"variadic function", func() { embedders.Registry[func(...int)](names) }, "non-variadic"},
		{"no method names", func() { embedders.Registry[func()]() }, "missing method names"},
		{"multiple name options", func() { embedders.Registry[func()](names, names) }, "multiple method name options"},
		{"missing input option", func() { embedders.Registry[func(string)](names) }, "requires 1 caller argument"},
		{"extra input option", func() { embedders.Registry[func()](names, stringArg) }, "does not match"},
		{"wrong input option type", func() { embedders.Registry[func(int)](names, stringArg) }, "does not match"},
		{"nil names function", func() { embedders.NamesFunc(nil) }, "nil method name function"},
		{"nil argument type", func() { embedders.Arg(false, nil) }, "nil argument type"},
		{"nil embedded source", func() { embedders.EmbedValue(false, nil) }, "nil embedded argument source"},
		{"zero ancestor distance", func() { embedders.Ascend[any](0) }, "at least one level"},
		{"non-struct preferred method", func() { embedders.PreferMethod[int]("Hook") }, "struct type and method name"},
		{"empty preferred method", func() { embedders.PreferMethod[struct{}]("") }, "struct type and method name"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			defer func() {
				if got := recover(); got == nil || !strings.Contains(fmt.Sprint(got), test.want) {
					t.Fatalf("panic = %v, want %q", got, test.want)
				}
			}()
			test.run()
		})
	}
}

type typedResultOptions struct{}

func (typedResultOptions) First() string { return "wrong type" }
func (typedResultOptions) Second() int   { return 42 }

func TestOptionsMethodNameFallbackOnResults(t *testing.T) {
	obj := &struct{ hook typedResultOptions }{}
	r := embedders.Registry[func() (int, error)](embedders.Names("First", "Second"))
	r.Register(obj)
	calls := r.Collect(obj)
	if len(calls) != 1 {
		t.Fatalf("collected %d hooks, want 1", len(calls))
	}
	if value, err := calls[0](); value != 42 || err != nil {
		t.Fatalf("fallback hook returned %d, %v", value, err)
	}
}

type ancestorInspection struct {
	got reflect.Value
}

func (h *ancestorInspection) Inspect(value reflect.Value) { h.got = value }

type inspectedParent struct {
	hook ancestorInspection
}

func (*inspectedParent) MarkParent() {}

type inspectedRoot struct {
	parent *inspectedParent `embedder:"initptr"`
}

func TestOptionsAncestorSources(t *testing.T) {
	type marker interface{ MarkParent() }
	tests := []struct {
		name   string
		source embedders.EmbedSource
		want   reflect.Type
	}{
		{"value constraint", embedders.Ascend[inspectedParent](1), reflect.TypeFor[inspectedParent]()},
		{"interface constraint", embedders.Ascend[marker](1), reflect.TypeFor[*inspectedParent]()},
		{"root ancestor", embedders.Ascend[*inspectedRoot](2), reflect.TypeFor[*inspectedRoot]()},
		{"wrong enclosing type", embedders.Ascend[*inspectedRoot](1), nil},
		{"unavailable ancestor", embedders.Ascend[any](3), nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r := embedders.Registry[func()](
				embedders.Names("Inspect"),
				embedders.EmbedValue(false, test.source),
			)
			obj := &inspectedRoot{}
			r.Register(obj)
			if err := r.Call(obj); err != nil {
				t.Fatal(err)
			}
			if test.want == nil {
				if obj.parent != nil || r.Count(obj) != 0 {
					t.Fatal("unavailable ancestor registered a hook")
				}
				return
			}
			if obj.parent == nil || r.Count(obj) != 1 {
				t.Fatal("ancestor source did not register a hook")
			}
			got := obj.parent.hook.got
			if !got.IsValid() || got.Type() != test.want {
				t.Fatalf("hook received %v, want a reflect.Value of %v", got, test.want)
			}
			var want any = obj.parent
			if test.want == reflect.TypeFor[*inspectedRoot]() {
				want = obj
			}
			if got.Kind() != reflect.Pointer {
				got = got.Addr()
			}
			if got.Interface() != want {
				t.Fatalf("ancestor = %p, want %p", got.Interface(), want)
			}
		})
	}
}
