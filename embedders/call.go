package embedders

import (
	"context"
	"fmt"
	"reflect"
	"slices"
)

type rootContextKey struct{}

// RootValueContext carries a pointer to the outermost struct passed to Call.
type RootValueContext struct {
	context.Context
	Root any
}

// Value provides the root metadata used by [RootContext] and delegates other lookups to the parent context.
func (r *RootValueContext) Value(key any) any {
	// Keep registry metadata on its own key so caller values still resolve through the original context.
	if key == (rootContextKey{}) {
		return r
	}
	return r.Context.Value(key)
}

// RootContext returns the root information attached by ContextArg, if present.
func RootContext(ctx context.Context) *RootValueContext {
	// Use the context lookup so a hook can wrap its context and keep the root.
	root, _ := ctx.Value(rootContextKey{}).(*RootValueContext)
	return root
}

// Call runs hooks in order, discards their data, and returns the first error with its field path.
// It requires all caller arguments.
// When hooks exist, it validates argument types and allocates nil pointers along the hook paths.
// A cache miss skips argument preparation.
// A hit uses reflection per hook.
func (r *MethodRegistry[F]) Call(obj any, args ...any) error {
	// Check arity even on cache misses because optional parameters apply to hook signatures, while callers supply every input of F.
	if len(args) != len(r.inputs) {
		return fmt.Errorf("embedders: got %d caller arguments, want %d", len(args), len(r.inputs))
	}

	// Look up the plan before preparing arguments so the no-hook path returns without allocating or walking any fields.
	p := r.planFor(obj)
	if p == nil {
		return nil
	}

	// Discard data here because the aggregate Call API reports status only.
	_, err := r.invoke(p.hooks, p.usesContext, obj, args, true)
	return err
}

func (r *MethodRegistry[F]) invoke(hooks []hook, usesContext bool, obj any, args []any, wrapError bool) ([]reflect.Value, error) {
	// Require a live, writable root so receiver pointers refer to the caller's model and allocations stay within its fields.
	object := objectValue(obj)
	root := indirect(object, false)
	if !root.IsValid() || !root.CanAddr() {
		return nil, fmt.Errorf("embedders: invocation requires a non-nil pointer or an addressable struct, got %v", object.Type())
	}

	// Prepare caller arguments once for all hooks.
	// Stack storage covers the common case and avoids an argument slice allocation.
	var small [8]reflect.Value
	input := small[:0]
	if len(args) > cap(input) {
		input = make([]reflect.Value, 0, len(args))
	}
	// Resolve the canonical *T once so every injected context identifies the same model for pointer chains and reflected roots.
	var instance any
	if usesContext {
		instance = root.Addr().Interface()
	}

	// Validate every caller input before invoking hooks so a bad later argument leaves the model untouched.
	for i, arg := range args {
		source := r.inputs[i]

		// Context arguments carry the root and preserve the caller's cancellation, deadline, and values.
		if source.kind == contextArg {
			ctx, ok := arg.(context.Context)
			if !ok && arg != nil {
				return nil, fmt.Errorf("embedders: argument %d has type %T, want %v", i+1, arg, source.typ)
			}
			// Build a context wrapper only when a selected hook uses it.
			var value reflect.Value
			if usesContext {
				if ctx == nil {
					ctx = context.Background()
				}
				value = reflect.ValueOf(&RootValueContext{Context: ctx, Root: instance})
			}
			input = append(input, value)
			continue
		}

		// Turn an untyped nil into the declared nil value for reflect.Call.
		value := reflect.ValueOf(arg)
		switch {
		case !value.IsValid() && nilable(source.typ):
			value = reflect.Zero(source.typ)
		case !value.IsValid() || !value.Type().AssignableTo(source.typ):
			return nil, fmt.Errorf("embedders: argument %d has type %T, want %v", i+1, arg, source.typ)
		}
		input = append(input, value)
	}

	// Resolve live fields so later hooks see earlier mutations, including replaced child pointers.
	// Keep the latest data for the typed API.
	var results []reflect.Value
	for i := range hooks {
		h := &hooks[i]
		var err error
		results, err = h.call(root, input)
		if err != nil {
			// Add path context for aggregate calls.
			// Collected functions return the hook's original error for direct inspection.
			if wrapError {
				err = fmt.Errorf("%s: %w", h.name, err)
			}
			return results, err
		}
	}
	return results, nil
}

func (h *hook) call(root reflect.Value, input []reflect.Value) ([]reflect.Value, error) {
	// Allocate the path and receiver before taking its address so pointer methods update the real field, including fields initially set to nil.
	parent, field := lookupField(root, h.path, true)
	receiver := indirect(field, true)
	if h.method.Type.In(0).Kind() == reflect.Pointer {
		receiver = receiver.Addr()
	}

	// Reflective calls take the receiver first.
	// Keep common argument lists on the stack and grow storage only for larger signatures.
	var small [8]reflect.Value
	args := small[:0]
	if len(h.bindings)+1 > cap(args) {
		args = make([]reflect.Value, 0, len(h.bindings)+1)
	}
	args = append(args, receiver)

	// Bind each hook parameter from its cached source to avoid signature matching during invocation.
	for _, b := range h.bindings {
		var value reflect.Value

		switch b.kind {
		case callArg, contextArg:
			// Reuse prepared inputs so every hook sees the same caller values.
			value = input[b.index]

		case fieldArg, rootFieldArg:
			// Copy the field index so a hook can retain or change its metadata without modifying the cached path.
			field := h.field
			if b.kind == rootFieldArg {
				field.Index = h.path
			}
			field.Index = slices.Clone(field.Index)
			value = reflect.ValueOf(field)

		case ancestorArg:
			// Reuse the direct parent from the receiver lookup.
			// Deeper lookups follow the already allocated receiver path.
			value = parent
			if b.index != len(h.path)-1 {
				_, value = lookupField(root, h.path[:b.index], false)
			}

			// Supply the exact pointer, value, or reflective view selected during registration for this parameter.
			value = indirect(value, false)
			if b.address {
				value = value.Addr()
			}
			if b.asReflect {
				value = reflect.ValueOf(value)
			}
		}
		args = append(args, value)
	}

	// Invoke user code on the actual receiver or its value copy.
	// Any model and argument mutations remain even if the hook returns an error.
	results := h.method.Func.Call(args)
	if !h.hasStatus {
		return results, nil
	}

	// Separate status from data so a nil concrete error counts as success.
	last := len(results) - 1
	status := results[last]
	if nilable(status.Type()) && status.IsNil() {
		return results[:last], nil
	}
	return results[:last], status.Interface().(error)
}

// Embedders returns the fields with registered hooks that are assignable to T.
// It prefers the field's pointer when both forms match and skips nil pointers.
// A miss returns nil.
// A hit reads each hook path and collects matching values.
func (r *MethodRegistry[F]) Embedders[T any](obj any) []T {
	// Use the same plan as Call so inspection and invocation agree about which field paths contain hooks.
	p := r.planFor(obj)
	if p == nil {
		return nil
	}
	// Read the existing instance without allocating nil branches.
	root := objectValue(obj)
	var result []T
	for _, h := range p.hooks {
		_, field := lookupField(root, h.path, false)
		value := indirect(field, false)
		if !value.IsValid() {
			continue
		}

		// Prefer the actual field pointer when it satisfies T.
		// The value also supports callers asking for a concrete value or value interface.
		if value.CanAddr() {
			if match, ok := value.Addr().Interface().(T); ok {
				result = append(result, match)
				continue
			}
		}
		if value.CanInterface() {
			if match, ok := value.Interface().(T); ok {
				result = append(result, match)
			}
		}
	}
	return result
}

// FieldByIndexNew returns the immediate parent and field at index, allocating nil pointers along the path.
// The terminal field keeps its declared type and nil state.
// The root can be a non-nil pointer or an addressable struct.
func FieldByIndexNew(root reflect.Value, index []int) (parent, field reflect.Value) {
	// Share the allocating path walk with invocation so both handle nil pointer chains and unexported fields consistently.
	return lookupField(root, index, true)
}

func lookupField(root reflect.Value, index []int, allocate bool) (parent, field reflect.Value) {
	// Walk one parent at a time to handle nil pointers and return the immediate parent alongside the field.
	parent, field = root, root
	for _, i := range index {
		parent = field
		owner := indirect(parent, allocate)
		if !owner.IsValid() {
			return parent, reflect.Value{}
		}
		field = accessible(owner.Field(i))
	}
	return parent, field
}

func objectValue(obj any) reflect.Value {
	// Unwrap reflected inputs to operate on the model they represent.
	if value, ok := obj.(reflect.Value); ok {
		return accessible(value)
	}
	return reflect.ValueOf(obj)
}

func indirect(value reflect.Value, allocate bool) reflect.Value {
	// Allocate only on the invocation path.
	// Inspection stops at a nil pointer because Elem returns an invalid value there.
	for value.Kind() == reflect.Pointer {
		if allocate && value.IsNil() {
			// Set writes to the model field so later hooks see this instance.
			value.Set(reflect.New(value.Type().Elem()))
		}
		value = value.Elem()
	}
	return accessible(value)
}

func accessible(value reflect.Value) reflect.Value {
	// Reflect hides unexported fields even when addressable.
	// Rebuild the view from the address so hooks can use those fields in place.
	if value.IsValid() && !value.CanInterface() && value.CanAddr() {
		return reflect.NewAt(value.Type(), value.Addr().UnsafePointer()).Elem()
	}
	return value
}

func nilable(typ reflect.Type) bool {
	// Limit nil handling to kinds that can represent nil, which lets reflective calls distinguish a typed zero from an absent argument.
	switch typ.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice, reflect.UnsafePointer:
		return true
	}
	return false
}
