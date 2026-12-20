package embedders

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/Nigel2392/versatile/acl"
)

// MethodRegistry caches compiled hooks per struct type.
// Unseen types auto-register on first use, repeat Register calls return immediately,
// and types with zero hooks are cached as emptyPlan so empty checks incur zero overhead.
type MethodRegistry[F any] struct {
	names      func(reflect.Type) []string
	preferred  map[methodKey]struct{}
	onlyDirect bool
	acl        acl.AllowList

	inputs    []argSpec
	arguments []argSpec

	signature   reflect.Type
	zeroResults []reflect.Value
	hasStatus   bool
	hasData     bool

	mu       sync.Mutex
	byStruct map[reflect.Type]*typePlan

	// Immutable lock-free map keyed by runtime type pointer for zero-reflect lookups.
	cache atomic.Pointer[map[unsafe.Pointer]*typePlan]
}

// Register discovers and compiles hooks for obj's struct type.
// Repeat calls for an already-registered type return lock-free without re-scanning.
func (r *MethodRegistry[F]) Register(obj any) {
	if obj == nil {
		return
	}
	if m := r.cache.Load(); m != nil {
		key := (*eface)(unsafe.Pointer(&obj)).typ
		if key != nil && key != reflectValueTypeKey && key != reflectTypeImplKey {
			if _, ok := (*m)[key]; ok {
				return
			}
		}
	}
	typ := extractType(obj)
	if typ == nil {
		return
	}
	if m := r.cache.Load(); m != nil {
		if _, ok := (*m)[typeKey(typ)]; ok {
			return
		}
	}
	r.registerType(typ)
}

// lookupPlan returns the cached *typePlan for obj without mutating the cache (nil if unseen).
func (r *MethodRegistry[F]) lookupPlan(obj any) *typePlan {
	if obj == nil {
		return emptyPlan
	}
	m := r.cache.Load()
	if m == nil {
		return nil
	}
	key := (*eface)(unsafe.Pointer(&obj)).typ
	if key != reflectValueTypeKey && key != reflectTypeImplKey {
		return (*m)[key]
	}
	typ := extractType(obj)
	if typ == nil {
		return emptyPlan
	}
	return (*m)[typeKey(typ)]
}

// planForCall returns the cached *typePlan for obj, auto-registering unseen types when called.
func (r *MethodRegistry[F]) planForCall(obj any) *typePlan {
	if p := r.lookupPlan(obj); p != nil {
		return p
	}
	typ := extractType(obj)
	if typ == nil {
		return emptyPlan
	}
	return r.registerType(typ)
}

func (r *MethodRegistry[F]) registerType(inputType reflect.Type) *typePlan {
	r.mu.Lock()
	defer r.mu.Unlock()

	key := typeKey(inputType)
	if m := r.cache.Load(); m != nil {
		if p, ok := (*m)[key]; ok {
			return p
		}
	}

	structType := indirectType(inputType)
	var p *typePlan
	if structType == nil || structType.Kind() != reflect.Struct {
		p = emptyPlan
	} else if existing, ok := r.byStruct[structType]; ok {
		p = existing
	} else {
		ptrType := reflect.PointerTo(structType)
		p = &typePlan{
			rootType:    structType,
			rootPtrType: ptrType,
			rootPtrKey:  typeKey(ptrType),
		}
		r.scan(p, []reflect.Type{structType}, nil, "")
		if len(p.hooks) == 0 {
			p = emptyPlan
		}
		if r.byStruct == nil {
			r.byStruct = make(map[reflect.Type]*typePlan)
		}
		r.byStruct[structType] = p
	}

	var next map[unsafe.Pointer]*typePlan
	if cur := r.cache.Load(); cur != nil {
		next = maps.Clone(*cur)
	} else {
		next = make(map[unsafe.Pointer]*typePlan, 3)
	}
	next[key] = p
	if structType != nil && structType.Kind() == reflect.Struct {
		next[typeKey(structType)] = p
		next[typeKey(reflect.PointerTo(structType))] = p
	}
	r.cache.Store(&next)
	return p
}

func extractType(obj any) reflect.Type {
	switch v := obj.(type) {
	case nil:
		return nil
	case reflect.Type:
		return v
	case reflect.Value:
		if !v.IsValid() {
			return nil
		}
		return v.Type()
	default:
		return reflect.TypeOf(obj)
	}
}

// Call runs all hooks on obj in declaration order through the single unified hookInvoker loop.
func (r *MethodRegistry[F]) Call(obj any, args ...any) error {
	if len(args) != len(r.inputs) {
		return fmt.Errorf("embedders: got %d caller arguments, want %d", len(args), len(r.inputs))
	}
	p := r.planForCall(obj)
	if len(p.hooks) == 0 {
		return nil
	}
	_, err := r.runHooks(p, p.hooks, p.usesContext, obj, args, true)
	return err
}

// ReflectCall runs all hooks on obj using pre-reflected arguments.
func (r *MethodRegistry[F]) ReflectCall(obj any, args []reflect.Value) error {
	if len(args) != len(r.inputs) {
		return fmt.Errorf("embedders: got %d caller arguments, want %d", len(args), len(r.inputs))
	}
	p := r.planForCall(obj)
	if len(p.hooks) == 0 {
		return nil
	}
	_, err := r.runReflectHooks(p, p.hooks, p.usesContext, obj, args, true)
	return err
}

// runReflectHooks validates reflected inputs and forwards them into runHooksResolved.
func (r *MethodRegistry[F]) runReflectHooks(p *typePlan, hooks []hook, usesCtx bool, obj any, args []reflect.Value, wrapErr bool) ([]reflect.Value, error) {
	rootPtr, instance, err := resolveRoot(p, obj, usesCtx)
	if err != nil {
		return nil, err
	}
	var small [8]any
	raw := small[:0]
	if len(args) > cap(raw) {
		raw = make([]any, 0, len(args))
	}
	for i, val := range args {
		if val.IsValid() {
			if !val.CanInterface() {
				return nil, fmt.Errorf("embedders: argument %d of type %v is not readable", i+1, val.Type())
			}
			raw = append(raw, val.Interface())
		} else {
			raw = append(raw, nil)
		}
	}
	return r.runHooksResolved(p, hooks, usesCtx, rootPtr, instance, raw, wrapErr)
}

// runHooks resolves obj and runs hooks via the unified callFrame.
func (r *MethodRegistry[F]) runHooks(p *typePlan, hooks []hook, usesCtx bool, obj any, args []any, wrapErr bool) ([]reflect.Value, error) {
	rootPtr, instance, err := resolveRoot(p, obj, usesCtx)
	if err != nil {
		return nil, err
	}
	return r.runHooksResolved(p, hooks, usesCtx, rootPtr, instance, args, wrapErr)
}

// runHooksResolved validates all caller inputs up front, then invokes each hook through its compiled hookInvoker.
func (r *MethodRegistry[F]) runHooksResolved(p *typePlan, hooks []hook, usesCtx bool, rootPtr unsafe.Pointer, instance any, args []any, wrapErr bool) ([]reflect.Value, error) {
	var smallIn [4]callInput
	var in []callInput
	if len(args) > 0 {
		if len(args) <= len(smallIn) {
			in = smallIn[:len(args)]
		} else {
			in = make([]callInput, len(args))
		}
	}

	for i, arg := range args {
		src := &r.inputs[i]
		if src.kind == argContext {
			ctx, ok := arg.(context.Context)
			if !ok && arg != nil {
				return nil, fmt.Errorf("embedders: argument %d has type %T, want %v", i+1, arg, src.typ)
			}
			var prepared context.Context
			if usesCtx {
				if ctx == nil {
					ctx = context.Background()
				}
				if rc, ok := ctx.(*RootValueContext); ok && rc.Root == instance {
					prepared = ctx
				} else {
					prepared = &RootValueContext{Context: ctx, Root: instance}
				}
			}
			in[i] = callInput{anyVal: prepared, iface: ctxToRawIface(prepared)}
			continue
		}

		aef := (*eface)(unsafe.Pointer(&arg))
		if aef.typ == nil {
			if !src.nilable {
				return nil, fmt.Errorf("embedders: argument %d has type <nil>, want %v", i+1, src.typ)
			}
			in[i] = callInput{anyVal: src.zeroVal}
			continue
		}

		if src.isAny {
			in[i] = callInput{anyVal: arg}
			continue
		}

		if src.isIface {
			itab, ok := src.itabs.lookup(aef.typ, arg)
			if !ok {
				return nil, fmt.Errorf("embedders: argument %d has type %v, want %v", i+1, reflect.TypeOf(arg), src.typ)
			}
			in[i] = callInput{anyVal: arg, iface: makeIface(itab, aef.data)}
			continue
		}

		if aef.typ != src.typeKey {
			argType := reflect.TypeOf(arg)
			if !argType.AssignableTo(src.typ) {
				return nil, fmt.Errorf("embedders: argument %d has type %v, want %v", i+1, argType, src.typ)
			}
		}
		in[i] = callInput{anyVal: arg}
	}

	var (
		ancPtrs [8]unsafe.Pointer
		rRoot   reflect.Value
		rIn     []reflect.Value
		argBuf  [8]reflect.Value
		results []reflect.Value
	)
	for i := range hooks {
		h := &hooks[i]
		if h.fnPtr != nil {
			var recvPtr unsafe.Pointer
			if h.direct {
				recvPtr = unsafe.Add(rootPtr, h.recvOffset)
			} else {
				recvPtr = h.resolvePtrs(rootPtr, &ancPtrs, true)
			}
			if err := h.dispatchMiniABI(rootPtr, recvPtr, &ancPtrs, in); err != nil {
				if wrapErr {
					return nil, fmt.Errorf("%s: %w", h.name, err)
				}
				return nil, err
			}
			continue
		}

		// Lazy reflection fallback for non-{ptr, iface} signatures or data-returning hooks.
		if !rRoot.IsValid() {
			rRoot = reflect.NewAt(p.rootType, rootPtr).Elem()
			rIn = make([]reflect.Value, len(in))
			for j := range in {
				if in[j].anyVal != nil {
					rIn[j] = reflect.ValueOf(in[j].anyVal)
				} else if r.inputs[j].kind != argContext {
					rIn[j] = reflect.Zero(r.inputs[j].typ)
				}
			}
		}
		var err error
		results, err = h.callReflect(rRoot, rIn, &argBuf)
		if err != nil {
			if wrapErr {
				return results, fmt.Errorf("%s: %w", h.name, err)
			}
			return results, err
		}
	}
	return results, nil
}

// Count returns the number of registered hooks for obj's type (0 if not yet registered).
func (r *MethodRegistry[F]) Count(obj any) int {
	if p := r.lookupPlan(obj); p != nil {
		return len(p.hooks)
	}
	return 0
}

// Walk visits every field branch containing a registered hook in declaration order.
func (r *MethodRegistry[F]) Walk(obj any, visit func(depth int, field reflect.StructField) bool) bool {
	p := r.lookupPlan(obj)
	if p == nil {
		return false
	}
	for _, field := range p.walk {
		field.Index = slices.Clone(field.Index)
		if visit(len(field.Index)-1, field) {
			return true
		}
	}
	return false
}

// Embedders returns all non-nil hooked field instances on obj assignable to T.
func (r *MethodRegistry[F]) Embedders[T any](obj any) []T {
	p := r.lookupPlan(obj)
	if p == nil || len(p.hooks) == 0 {
		return nil
	}

	// Fast byte-offset path when obj is the canonical *T root pointer.
	ef := (*eface)(unsafe.Pointer(&obj))
	if ef.typ == p.rootPtrKey {
		if ef.data == nil {
			return nil
		}
		var result []T
		for i := range p.hooks {
			h := &p.hooks[i]
			var ptr unsafe.Pointer
			if h.direct {
				ptr = unsafe.Add(ef.data, h.recvOffset)
			} else {
				ptr = h.resolvePtrs(ef.data, nil, false)
				if ptr == nil {
					continue
				}
			}
			if match, ok := makeEface(h.recvPtrKey, ptr).(T); ok {
				result = append(result, match)
				continue
			}
			if match, ok := reflect.NewAt(h.recvType, ptr).Elem().Interface().(T); ok {
				result = append(result, match)
			}
		}
		return result
	}

	root := objectValue(obj)
	var result []T
	for i := range p.hooks {
		_, field := lookupField(root, p.hooks[i].path, false)
		val := indirect(field, false)
		if !val.IsValid() {
			continue
		}
		if val.CanAddr() {
			if match, ok := val.Addr().Interface().(T); ok {
				result = append(result, match)
				continue
			}
		}
		if val.CanInterface() {
			if match, ok := val.Interface().(T); ok {
				result = append(result, match)
			}
		}
	}
	return result
}

// Func returns a bound function with signature F that runs all hooks on obj.
func (r *MethodRegistry[F]) Func(obj any) F {
	switch any((*F)(nil)).(type) {
	case *func():
		return any(func() {
			if err := r.Call(obj); err != nil {
				panic(err)
			}
		}).(F)
	case *func() error:
		return any(func() error { return r.Call(obj) }).(F)
	case *func(context.Context):
		return any(func(ctx context.Context) {
			if err := r.Call(obj, ctx); err != nil {
				panic(err)
			}
		}).(F)
	case *func(context.Context) error:
		return any(func(ctx context.Context) error { return r.Call(obj, ctx) }).(F)
	}
	return r.makeFunc(obj, nil, -1)
}

// Collect returns one bound function per registered hook on obj in declaration order.
func (r *MethodRegistry[F]) Collect(obj any) []F {
	p := r.lookupPlan(obj)
	if p == nil || len(p.hooks) == 0 {
		return nil
	}
	funcs := make([]F, len(p.hooks))
	for i := range funcs {
		if fn, ok := r.collectTyped(obj, p, i); ok {
			funcs[i] = fn
			continue
		}
		funcs[i] = r.makeFunc(obj, p, i)
	}
	return funcs
}

func (r *MethodRegistry[F]) collectTyped(obj any, p *typePlan, idx int) (F, bool) {
	var zero F
	hooks := p.hooks[idx : idx+1]
	usesCtx := hooks[0].usesContext
	switch any((*F)(nil)).(type) {
	case *func():
		return any(func() {
			if _, err := r.runHooks(p, hooks, usesCtx, obj, nil, false); err != nil {
				panic(err)
			}
		}).(F), true
	case *func() error:
		return any(func() error {
			_, err := r.runHooks(p, hooks, usesCtx, obj, nil, false)
			return err
		}).(F), true
	case *func(context.Context):
		return any(func(ctx context.Context) {
			var a [1]any
			a[0] = ctx
			if _, err := r.runHooks(p, hooks, usesCtx, obj, a[:], false); err != nil {
				panic(err)
			}
		}).(F), true
	case *func(context.Context) error:
		return any(func(ctx context.Context) error {
			var a [1]any
			a[0] = ctx
			_, err := r.runHooks(p, hooks, usesCtx, obj, a[:], false)
			return err
		}).(F), true
	}
	return zero, false
}

func (r *MethodRegistry[F]) makeFunc(obj any, collected *typePlan, index int) F {
	return reflect.MakeFunc(r.signature, func(args []reflect.Value) []reflect.Value {
		p := collected
		if p == nil {
			p = r.planForCall(obj)
		}
		if len(p.hooks) == 0 {
			return r.zeroResults
		}

		hooks, usesCtx := p.hooks, p.usesContext
		if collected != nil {
			hooks = hooks[index : index+1]
			usesCtx = hooks[0].usesContext
		}
		data, err := r.runReflectHooks(p, hooks, usesCtx, obj, args, collected == nil)
		return r.formatResults(data, err)
	}).Interface().(F)
}

func (r *MethodRegistry[F]) formatResults(data []reflect.Value, err error) []reflect.Value {
	if err != nil && !r.hasStatus {
		panic(err)
	}
	if len(data) == 0 {
		if err == nil {
			return r.zeroResults
		}
		res := slices.Clone(r.zeroResults)
		res[len(res)-1] = reflect.ValueOf(err)
		return res
	}
	if !r.hasStatus {
		return data
	}
	status := r.zeroResults[len(r.zeroResults)-1]
	if err != nil {
		status = reflect.ValueOf(err)
	}
	return append(data, status)
}
