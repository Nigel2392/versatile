package embedders_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/Nigel2392/versatile/embedders"
)

type reflectedOutput struct {
	context context.Context
}

func (h *reflectedOutput) Write(ctx context.Context, output *[]string) {
	h.context = ctx
	if output != nil {
		*output = append(*output, "written")
	}
}

func TestReflectRegistry(t *testing.T) {
	model := &struct{ hook reflectedOutput }{}
	ctx := t.Context()
	var output []string
	args := []reflect.Value{reflect.ValueOf(ctx), reflect.ValueOf(&output)}
	signature := reflect.FuncOf(
		[]reflect.Type{reflect.TypeFor[context.Context](), args[1].Type()},
		[]reflect.Type{reflect.TypeFor[error]()},
		false,
	)
	r := embedders.ReflectRegistry(signature,
		embedders.Names("Write"),
		embedders.ContextArg(false),
		embedders.Arg(false, args[1].Type()),
	)
	r.Register(model)

	if err := r.ReflectCall(model, args); err != nil {
		t.Fatal(err)
	}
	if len(output) != 1 || output[0] != "written" {
		t.Fatalf("output = %v, want [written]", output)
	}
	if got := embedders.RootContext(model.hook.context); got == nil || got.Root != model {
		t.Fatalf("root context = %v, want %p", got, model)
	}
	if args[0].Interface() != ctx {
		t.Fatal("ReflectCall modified the caller's context argument")
	}

	bound, ok := r.Func(model).(func(context.Context, *[]string) error)
	if !ok {
		t.Fatal("Func did not return a function with the runtime signature")
	}
	if err := bound(ctx, &output); err != nil || len(output) != 2 {
		t.Fatalf("bound call wrote %v, error %v", output, err)
	}

	if err := r.ReflectCall(model, []reflect.Value{{}, {}}); err != nil {
		t.Fatalf("nil reflected arguments failed: %v", err)
	}
	if err := r.ReflectCall(model, args[:1]); err == nil {
		t.Fatal("ReflectCall accepted too few arguments")
	}
}

func TestReflectCallRejectsUnreadableValue(t *testing.T) {
	model := &struct{ hook reflectedOutput }{}
	r := embedders.Registry[func(context.Context, *[]string)](
		embedders.Names("Write"),
		embedders.ContextArg(false),
		embedders.Arg(false, reflect.TypeFor[*[]string]()),
	)
	r.Register(model)
	value := reflect.ValueOf(struct{ private *[]string }{}).Field(0)
	if err := r.ReflectCall(model, []reflect.Value{reflect.ValueOf(t.Context()), value}); err == nil {
		t.Fatal("ReflectCall accepted a value obtained from an unexported field")
	}
	if model.hook.context != nil {
		t.Fatal("ReflectCall invoked the hook with invalid arguments")
	}
}
