package embedders

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"unsafe"
)

// All unsafe / Go interface-word / ABI logic is isolated in this file.
// Everything outside invoke.go only interacts with hooks through hookInvoker.

// eface matches Go's empty interface (any) two-word header: {rtype, data}.
type eface struct {
	typ  unsafe.Pointer
	data unsafe.Pointer
}

// ifaceWords matches Go's non-empty interface two-word header: {itab, data}.
type ifaceWords struct {
	word0 uintptr
	data  unsafe.Pointer
}

// rawIface is a 2-word non-empty interface slot used by the compact {ptr, iface} ABI dispatcher.
type rawIface interface {
	__embeddersRawIface()
}

var (
	reflectValueTypeKey = typeKey(reflectValueType)
	reflectTypeImplKey  = func() unsafe.Pointer {
		var x any = reflect.TypeFor[int]()
		return (*eface)(unsafe.Pointer(&x)).typ
	}()
)

func typeKey(typ reflect.Type) unsafe.Pointer {
	return reflect.ValueOf(typ).UnsafePointer()
}

func makeEface(typ, data unsafe.Pointer) any {
	var out any
	*(*eface)(unsafe.Pointer(&out)) = eface{typ: typ, data: data}
	return out
}

func makeIface(word0 uintptr, data unsafe.Pointer) rawIface {
	var out rawIface
	*(*ifaceWords)(unsafe.Pointer(&out)) = ifaceWords{word0: word0, data: data}
	return out
}

func ctxToRawIface(ctx context.Context) rawIface {
	return *(*rawIface)(unsafe.Pointer(&ctx))
}

func anyToRawIface(v any) rawIface {
	return *(*rawIface)(unsafe.Pointer(&v))
}

// lookupItab asks Go's runtime (via reflect.Value.Convert) to build the authentic itab
// pairing concreteType with ifaceType. Called only on cold cache misses.
func lookupItab(concreteType, ifaceType reflect.Type) uintptr {
	converted := reflect.Zero(concreteType).Convert(ifaceType)
	dst := reflect.New(ifaceType).Elem()
	dst.Set(converted)
	return (*ifaceWords)(dst.Addr().UnsafePointer()).word0
}

// itabCache maps concrete runtime type pointers to precomputed itabs for one target interface.
type itabEntry struct {
	srcTyp unsafe.Pointer
	itab   uintptr
}

type itabCache struct {
	target reflect.Type
	mu     sync.Mutex
	snap   atomic.Pointer[[]itabEntry]
}

func (c *itabCache) lookup(srcTyp unsafe.Pointer, arg any) (uintptr, bool) {
	if s := c.snap.Load(); s != nil {
		for _, e := range *s {
			if e.srcTyp == srcTyp {
				return e.itab, true
			}
		}
	}
	argType := reflect.TypeOf(arg)
	if !argType.AssignableTo(c.target) {
		return 0, false
	}
	itab := lookupItab(argType, c.target)
	c.mu.Lock()
	defer c.mu.Unlock()
	var next []itabEntry
	if cur := c.snap.Load(); cur != nil {
		for _, e := range *cur {
			if e.srcTyp == srcTyp {
				return e.itab, true
			}
		}
		next = append(slices.Clone(*cur), itabEntry{srcTyp: srcTyp, itab: itab})
	} else {
		next = []itabEntry{{srcTyp: srcTyp, itab: itab}}
	}
	c.snap.Store(&next)
	return itab, true
}

// callInput holds one validated caller argument in both any and pre-resolved interface form.
type callInput struct {
	anyVal any
	iface  rawIface
}

// argConv specifies how a mini-ABI hook materializes one {ptr, iface} argument from stack inputs.
type argConv uint8

const (
	convNone argConv = iota
	convCallPtr
	convCallAny
	convCallSameIface
	convCallFixedIface
	convCallCacheIface
	convContext
	convAncPtr
	convAncIface
	convAncAny
)

// compileHook precomputes field offsets and, when eligible ({ptr, iface} × 0..3 args, no data
// returns), binds h.fnPtr and h.shape for zero-alloc mini-ABI dispatch.
func (r *MethodRegistry[F]) compileHook(ancestors []reflect.Type, h *hook) {
	compilePath(ancestors[0], h)

	if r.hasData || !h.ptrRecv || len(h.bindings) > 3 || (!h.direct && len(h.path) > 8) {
		return
	}

	// Bit i of mask is 0 for ptr (1-word unsafe.Pointer), 1 for iface (2-word rawIface).
	var mask uint8
	for i := range h.bindings {
		b := &h.bindings[i]
		target := h.method.Type.In(i + 1)

		var isIface bool
		switch target.Kind() {
		case reflect.Pointer, reflect.UnsafePointer, reflect.Map, reflect.Chan, reflect.Func:
			isIface = false
		case reflect.Interface:
			isIface = true
			mask |= 1 << uint(i)
		default:
			return
		}

		switch b.kind {
		case argContext:
			if !isIface {
				return
			}
			b.conv = convContext

		case argAncestor:
			if b.asReflect || !b.address {
				return
			}
			if !isIface {
				b.conv = convAncPtr
			} else if target.NumMethod() == 0 {
				b.conv = convAncAny
				b.srcTypeKey = typeKey(reflect.PointerTo(ancestors[b.index]))
			} else {
				b.conv = convAncIface
				b.fixedWord0 = lookupItab(reflect.PointerTo(ancestors[b.index]), target)
			}

		case argCall:
			src := &r.inputs[b.index]
			if !isIface {
				if src.isIface || src.isAny {
					return
				}
				b.conv = convCallPtr
			} else if target.NumMethod() == 0 {
				b.conv = convCallAny
			} else if src.isIface && src.typ == target {
				b.conv = convCallSameIface
			} else if !src.isIface && !src.isAny {
				b.conv = convCallFixedIface
				b.srcTypeKey = src.typeKey
				b.fixedWord0 = lookupItab(src.typ, target)
				b.itabs = &itabCache{target: target}
			} else {
				b.conv = convCallCacheIface
				b.itabs = &itabCache{target: target}
			}

		default:
			return
		}
	}

	fnAny := h.method.Func.Interface()
	h.fnPtr = (*eface)(unsafe.Pointer(&fnAny)).data
	shape := uint16(len(h.bindings))<<4 | uint16(mask)<<1
	if h.hasStatus {
		shape |= 1
	}
	h.shape = shape
}

func (h *hook) evalPtr(b *binding, rootPtr unsafe.Pointer, ancPtrs *[8]unsafe.Pointer, in []callInput) unsafe.Pointer {
	if b.conv == convCallPtr {
		return (*eface)(unsafe.Pointer(&in[b.index].anyVal)).data
	}
	if h.direct {
		return unsafe.Add(rootPtr, b.offset)
	}
	return ancPtrs[b.index]
}

func (h *hook) evalIface(b *binding, rootPtr unsafe.Pointer, ancPtrs *[8]unsafe.Pointer, in []callInput) rawIface {
	switch b.conv {
	case convContext, convCallSameIface:
		return in[b.index].iface
	case convCallAny:
		return anyToRawIface(in[b.index].anyVal)
	case convCallFixedIface:
		ef := (*eface)(unsafe.Pointer(&in[b.index].anyVal))
		if ef.data == nil {
			return nil
		}
		if ef.typ == b.srcTypeKey {
			return makeIface(b.fixedWord0, ef.data)
		}
		itab, _ := b.itabs.lookup(ef.typ, in[b.index].anyVal)
		return makeIface(itab, ef.data)
	case convCallCacheIface:
		ef := (*eface)(unsafe.Pointer(&in[b.index].anyVal))
		if ef.data == nil {
			return nil
		}
		itab, _ := b.itabs.lookup(ef.typ, in[b.index].anyVal)
		return makeIface(itab, ef.data)
	case convAncIface:
		p := ancPtrs[b.index]
		if h.direct {
			p = unsafe.Add(rootPtr, b.offset)
		}
		return makeIface(b.fixedWord0, p)
	case convAncAny:
		p := ancPtrs[b.index]
		if h.direct {
			p = unsafe.Add(rootPtr, b.offset)
		}
		return anyToRawIface(makeEface(b.srcTypeKey, p))
	}
	return nil
}

// dispatchMiniABI invokes h.fnPtr directly with stack-only state (zero heap escapes).
// Bit layout of h.shape: [arity:2][arg2:1][arg1:1][arg0:1][hasErr:1].
func (h *hook) dispatchMiniABI(rootPtr, r unsafe.Pointer, ancPtrs *[8]unsafe.Pointer, in []callInput) error {
	fn := unsafe.Pointer(&h.fnPtr)
	b := h.bindings
	switch h.shape {
	// 0 args
	case 0<<4 | 0<<1 | 0:
		(*(*func(unsafe.Pointer))(fn))(r)
	case 0<<4 | 0<<1 | 1:
		return (*(*func(unsafe.Pointer) error)(fn))(r)
	// 1 arg: P, I
	case 1<<4 | 0<<1 | 0:
		(*(*func(unsafe.Pointer, unsafe.Pointer))(fn))(r, h.evalPtr(&b[0], rootPtr, ancPtrs, in))
	case 1<<4 | 0<<1 | 1:
		return (*(*func(unsafe.Pointer, unsafe.Pointer) error)(fn))(r, h.evalPtr(&b[0], rootPtr, ancPtrs, in))
	case 1<<4 | 1<<1 | 0:
		(*(*func(unsafe.Pointer, rawIface))(fn))(r, h.evalIface(&b[0], rootPtr, ancPtrs, in))
	case 1<<4 | 1<<1 | 1:
		return (*(*func(unsafe.Pointer, rawIface) error)(fn))(r, h.evalIface(&b[0], rootPtr, ancPtrs, in))
	// 2 args: PP, IP, PI, II
	case 2<<4 | 0<<1 | 0:
		(*(*func(unsafe.Pointer, unsafe.Pointer, unsafe.Pointer))(fn))(r, h.evalPtr(&b[0], rootPtr, ancPtrs, in), h.evalPtr(&b[1], rootPtr, ancPtrs, in))
	case 2<<4 | 0<<1 | 1:
		return (*(*func(unsafe.Pointer, unsafe.Pointer, unsafe.Pointer) error)(fn))(r, h.evalPtr(&b[0], rootPtr, ancPtrs, in), h.evalPtr(&b[1], rootPtr, ancPtrs, in))
	case 2<<4 | 1<<1 | 0:
		(*(*func(unsafe.Pointer, rawIface, unsafe.Pointer))(fn))(r, h.evalIface(&b[0], rootPtr, ancPtrs, in), h.evalPtr(&b[1], rootPtr, ancPtrs, in))
	case 2<<4 | 1<<1 | 1:
		return (*(*func(unsafe.Pointer, rawIface, unsafe.Pointer) error)(fn))(r, h.evalIface(&b[0], rootPtr, ancPtrs, in), h.evalPtr(&b[1], rootPtr, ancPtrs, in))
	case 2<<4 | 2<<1 | 0:
		(*(*func(unsafe.Pointer, unsafe.Pointer, rawIface))(fn))(r, h.evalPtr(&b[0], rootPtr, ancPtrs, in), h.evalIface(&b[1], rootPtr, ancPtrs, in))
	case 2<<4 | 2<<1 | 1:
		return (*(*func(unsafe.Pointer, unsafe.Pointer, rawIface) error)(fn))(r, h.evalPtr(&b[0], rootPtr, ancPtrs, in), h.evalIface(&b[1], rootPtr, ancPtrs, in))
	case 2<<4 | 3<<1 | 0:
		(*(*func(unsafe.Pointer, rawIface, rawIface))(fn))(r, h.evalIface(&b[0], rootPtr, ancPtrs, in), h.evalIface(&b[1], rootPtr, ancPtrs, in))
	case 2<<4 | 3<<1 | 1:
		return (*(*func(unsafe.Pointer, rawIface, rawIface) error)(fn))(r, h.evalIface(&b[0], rootPtr, ancPtrs, in), h.evalIface(&b[1], rootPtr, ancPtrs, in))
	// 3 args: PPP..III
	case 3<<4 | 0<<1 | 0:
		(*(*func(unsafe.Pointer, unsafe.Pointer, unsafe.Pointer, unsafe.Pointer))(fn))(r, h.evalPtr(&b[0], rootPtr, ancPtrs, in), h.evalPtr(&b[1], rootPtr, ancPtrs, in), h.evalPtr(&b[2], rootPtr, ancPtrs, in))
	case 3<<4 | 0<<1 | 1:
		return (*(*func(unsafe.Pointer, unsafe.Pointer, unsafe.Pointer, unsafe.Pointer) error)(fn))(r, h.evalPtr(&b[0], rootPtr, ancPtrs, in), h.evalPtr(&b[1], rootPtr, ancPtrs, in), h.evalPtr(&b[2], rootPtr, ancPtrs, in))
	case 3<<4 | 1<<1 | 0:
		(*(*func(unsafe.Pointer, rawIface, unsafe.Pointer, unsafe.Pointer))(fn))(r, h.evalIface(&b[0], rootPtr, ancPtrs, in), h.evalPtr(&b[1], rootPtr, ancPtrs, in), h.evalPtr(&b[2], rootPtr, ancPtrs, in))
	case 3<<4 | 1<<1 | 1:
		return (*(*func(unsafe.Pointer, rawIface, unsafe.Pointer, unsafe.Pointer) error)(fn))(r, h.evalIface(&b[0], rootPtr, ancPtrs, in), h.evalPtr(&b[1], rootPtr, ancPtrs, in), h.evalPtr(&b[2], rootPtr, ancPtrs, in))
	case 3<<4 | 2<<1 | 0:
		(*(*func(unsafe.Pointer, unsafe.Pointer, rawIface, unsafe.Pointer))(fn))(r, h.evalPtr(&b[0], rootPtr, ancPtrs, in), h.evalIface(&b[1], rootPtr, ancPtrs, in), h.evalPtr(&b[2], rootPtr, ancPtrs, in))
	case 3<<4 | 2<<1 | 1:
		return (*(*func(unsafe.Pointer, unsafe.Pointer, rawIface, unsafe.Pointer) error)(fn))(r, h.evalPtr(&b[0], rootPtr, ancPtrs, in), h.evalIface(&b[1], rootPtr, ancPtrs, in), h.evalPtr(&b[2], rootPtr, ancPtrs, in))
	case 3<<4 | 3<<1 | 0:
		(*(*func(unsafe.Pointer, rawIface, rawIface, unsafe.Pointer))(fn))(r, h.evalIface(&b[0], rootPtr, ancPtrs, in), h.evalIface(&b[1], rootPtr, ancPtrs, in), h.evalPtr(&b[2], rootPtr, ancPtrs, in))
	case 3<<4 | 3<<1 | 1:
		return (*(*func(unsafe.Pointer, rawIface, rawIface, unsafe.Pointer) error)(fn))(r, h.evalIface(&b[0], rootPtr, ancPtrs, in), h.evalIface(&b[1], rootPtr, ancPtrs, in), h.evalPtr(&b[2], rootPtr, ancPtrs, in))
	case 3<<4 | 4<<1 | 0:
		(*(*func(unsafe.Pointer, unsafe.Pointer, unsafe.Pointer, rawIface))(fn))(r, h.evalPtr(&b[0], rootPtr, ancPtrs, in), h.evalPtr(&b[1], rootPtr, ancPtrs, in), h.evalIface(&b[2], rootPtr, ancPtrs, in))
	case 3<<4 | 4<<1 | 1:
		return (*(*func(unsafe.Pointer, unsafe.Pointer, unsafe.Pointer, rawIface) error)(fn))(r, h.evalPtr(&b[0], rootPtr, ancPtrs, in), h.evalPtr(&b[1], rootPtr, ancPtrs, in), h.evalIface(&b[2], rootPtr, ancPtrs, in))
	case 3<<4 | 5<<1 | 0:
		(*(*func(unsafe.Pointer, rawIface, unsafe.Pointer, rawIface))(fn))(r, h.evalIface(&b[0], rootPtr, ancPtrs, in), h.evalPtr(&b[1], rootPtr, ancPtrs, in), h.evalIface(&b[2], rootPtr, ancPtrs, in))
	case 3<<4 | 5<<1 | 1:
		return (*(*func(unsafe.Pointer, rawIface, unsafe.Pointer, rawIface) error)(fn))(r, h.evalIface(&b[0], rootPtr, ancPtrs, in), h.evalPtr(&b[1], rootPtr, ancPtrs, in), h.evalIface(&b[2], rootPtr, ancPtrs, in))
	case 3<<4 | 6<<1 | 0:
		(*(*func(unsafe.Pointer, unsafe.Pointer, rawIface, rawIface))(fn))(r, h.evalPtr(&b[0], rootPtr, ancPtrs, in), h.evalIface(&b[1], rootPtr, ancPtrs, in), h.evalIface(&b[2], rootPtr, ancPtrs, in))
	case 3<<4 | 6<<1 | 1:
		return (*(*func(unsafe.Pointer, unsafe.Pointer, rawIface, rawIface) error)(fn))(r, h.evalPtr(&b[0], rootPtr, ancPtrs, in), h.evalIface(&b[1], rootPtr, ancPtrs, in), h.evalIface(&b[2], rootPtr, ancPtrs, in))
	case 3<<4 | 7<<1 | 0:
		(*(*func(unsafe.Pointer, rawIface, rawIface, rawIface))(fn))(r, h.evalIface(&b[0], rootPtr, ancPtrs, in), h.evalIface(&b[1], rootPtr, ancPtrs, in), h.evalIface(&b[2], rootPtr, ancPtrs, in))
	case 3<<4 | 7<<1 | 1:
		return (*(*func(unsafe.Pointer, rawIface, rawIface, rawIface) error)(fn))(r, h.evalIface(&b[0], rootPtr, ancPtrs, in), h.evalIface(&b[1], rootPtr, ancPtrs, in), h.evalIface(&b[2], rootPtr, ancPtrs, in))
	}
	return nil
}

// compilePath precomputes cumulative byte offsets (for direct value paths) and pointer-allocation hops.
func compilePath(rootType reflect.Type, h *hook) {
	steps := make([]pathStep, len(h.path))
	cur := rootType
	allDirect := true
	var cumulative uintptr
	var depthOffsets [8]uintptr
	var extra []uintptr
	if len(h.path) > len(depthOffsets) {
		extra = make([]uintptr, len(h.path))
	}

	for d, fieldIdx := range h.path {
		if extra != nil {
			extra[d] = cumulative
		} else {
			depthOffsets[d] = cumulative
		}
		sf := cur.Field(fieldIdx)
		ft := sf.Type
		var ptrElems []reflect.Type
		for ft.Kind() == reflect.Pointer {
			allDirect = false
			ft = ft.Elem()
			ptrElems = append(ptrElems, ft)
		}
		steps[d] = pathStep{offset: sf.Offset, ptrElems: ptrElems}
		cumulative += sf.Offset
		cur = ft
	}

	h.steps = steps
	h.recvType = cur
	h.recvPtrKey = typeKey(reflect.PointerTo(cur))
	h.direct = allDirect
	if allDirect {
		h.recvOffset = cumulative
		for i := range h.bindings {
			b := &h.bindings[i]
			if b.kind == argAncestor {
				if extra != nil {
					b.offset = extra[b.index]
				} else {
					b.offset = depthOffsets[b.index]
				}
			}
		}
	}
}

func (h *hook) resolvePtrs(rootPtr unsafe.Pointer, ancPtrs *[8]unsafe.Pointer, allocate bool) unsafe.Pointer {
	cur := rootPtr
	for d := range h.steps {
		if ancPtrs != nil && d < len(ancPtrs) {
			ancPtrs[d] = cur
		}
		step := &h.steps[d]
		slot := unsafe.Add(cur, step.offset)
		for _, elemType := range step.ptrElems {
			next := *(*unsafe.Pointer)(slot)
			if next == nil {
				if !allocate {
					return nil
				}
				next = reflect.New(elemType).UnsafePointer()
				*(*unsafe.Pointer)(slot) = next
			}
			slot = next
		}
		cur = slot
	}
	return cur
}

// resolveRoot extracts the addressable struct pointer and canonical *T without reflect.Value for *T inputs.
func resolveRoot(p *typePlan, obj any, needInstance bool) (unsafe.Pointer, any, error) {
	ef := (*eface)(unsafe.Pointer(&obj))
	if ef.typ == p.rootPtrKey {
		if ef.data == nil {
			return nil, nil, fmt.Errorf("embedders: invocation requires a non-nil pointer or an addressable struct, got %v", p.rootPtrType)
		}
		return ef.data, obj, nil
	}

	object := objectValue(obj)
	root := indirect(object, false)
	if !root.IsValid() || !root.CanAddr() {
		return nil, nil, fmt.Errorf("embedders: invocation requires a non-nil pointer or an addressable struct, got %v", object.Type())
	}
	rootPtr := root.Addr().UnsafePointer()
	if needInstance {
		return rootPtr, makeEface(p.rootPtrKey, rootPtr), nil
	}
	return rootPtr, nil, nil
}

// callReflect is the 25-line reflection fallback used for StructField, scalar, 4+ arg, or data-returning hooks.
func (h *hook) callReflect(root reflect.Value, input []reflect.Value, buf *[8]reflect.Value) ([]reflect.Value, error) {
	parent, field := lookupField(root, h.path, true)
	receiver := indirect(field, true)
	if h.ptrRecv {
		receiver = receiver.Addr()
	}

	need := len(h.bindings) + 1
	var callArgs []reflect.Value
	if need <= len(buf) {
		callArgs = buf[:need]
	} else {
		callArgs = make([]reflect.Value, need)
	}
	callArgs[0] = receiver

	for i, b := range h.bindings {
		switch b.kind {
		case argCall, argContext:
			callArgs[i+1] = input[b.index]
		case argField, argRootField:
			sf := h.field
			if b.kind == argRootField {
				sf.Index = h.path
			}
			sf.Index = slices.Clone(sf.Index)
			callArgs[i+1] = reflect.ValueOf(sf)
		case argAncestor:
			anc := parent
			if b.index != len(h.path)-1 {
				_, anc = lookupField(root, h.path[:b.index], false)
			}
			anc = indirect(anc, false)
			if b.address {
				anc = anc.Addr()
			}
			if b.asReflect {
				anc = reflect.ValueOf(anc)
			}
			callArgs[i+1] = anc
		}
	}

	results := h.method.Func.Call(callArgs)
	if !h.hasStatus {
		return results, nil
	}
	last := len(results) - 1
	status := results[last]
	if nilable(status.Type()) && status.IsNil() {
		return results[:last], nil
	}
	return results[:last], status.Interface().(error)
}

// FieldByIndexNew returns the immediate parent and field at index, allocating nil pointers along the path.
func FieldByIndexNew(root reflect.Value, index []int) (parent, field reflect.Value) {
	return lookupField(root, index, true)
}

func lookupField(root reflect.Value, index []int, allocate bool) (parent, field reflect.Value) {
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
	if v, ok := obj.(reflect.Value); ok {
		return accessible(v)
	}
	return reflect.ValueOf(obj)
}

func indirect(v reflect.Value, allocate bool) reflect.Value {
	for v.Kind() == reflect.Pointer {
		if allocate && v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		v = v.Elem()
	}
	return accessible(v)
}

func accessible(v reflect.Value) reflect.Value {
	if v.IsValid() && !v.CanInterface() && v.CanAddr() {
		return reflect.NewAt(v.Type(), v.Addr().UnsafePointer()).Elem()
	}
	return v
}

func nilable(typ reflect.Type) bool {
	switch typ.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice, reflect.UnsafePointer:
		return true
	}
	return false
}
