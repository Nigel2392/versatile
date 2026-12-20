package embedders_test

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/Nigel2392/versatile/embedders"
)

type checkFunc func(*[]string) error

func TestFuncBindsObjectAndUsesCurrentRegistration(t *testing.T) {
	r := embedders.Registry[checkFunc](
		embedders.Names("Check"),
		embedders.Arg(false, reflect.TypeFor[*[]string]()),
		embedders.EmbedValue(false, embedders.STRUCT_FIELD),
	)
	obj := &checkModel{}
	fn := r.Func(obj)
	var out []string
	if err := fn(&out); err != nil || !slices.Equal(out, []string{"first", "second", "third", "last"}) {
		t.Fatalf("bound call before registration = %v, %v", out, err)
	}

	out = nil; r.Register(obj)
	if err := fn(&out); err != nil || !slices.Equal(out, []string{"first", "second", "third", "last"}) {
		t.Fatalf("bound call after registration = %v, %v", out, err)
	}
	if obj.branch == nil || obj.branch.third == nil || obj.last == nil {
		t.Fatal("bound call did not initialize the same object")
	}

	failure := errors.New("check failed")
	obj.branch.third.err = failure
	out = nil
	if err := fn(&out); !errors.Is(err, failure) || !slices.Equal(out, []string{"first", "second", "third"}) {
		t.Fatalf("bound call on error = %v, %v", out, err)
	}
}

func TestFuncWithNoResults(t *testing.T) {
	r := embedders.Registry[func()](embedders.Names("Increment"))
	obj := &counterModel[int]{}
	r.Register(obj)
	fn := r.Func(obj)
	fn()
	if obj.calls != 1 {
		t.Fatalf("bound hook called %d times, want 1", obj.calls)
	}
}

func TestFuncWithNoErrorResultPanicsOnHookError(t *testing.T) {
	r := embedders.Registry[func(*[]string)](
		embedders.Names("Check"),
		embedders.Arg(false, reflect.TypeFor[*[]string]()),
		embedders.EmbedValue(false, embedders.STRUCT_FIELD),
	)
	failure := errors.New("check failed")
	obj := &checkModel{first: checkedField{err: failure}}
	r.Register(obj)
	fn := r.Func(obj)
	defer func() {
		err, ok := recover().(error)
		if !ok || !errors.Is(err, failure) {
			t.Fatalf("bound call panic = %v, want %v", err, failure)
		}
	}()
	var out []string
	fn(&out)
}
