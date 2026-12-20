package embedders

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"unsafe"
)

// emptyPlan is cached for types with zero matching hooks so empty checks happen
// in the exact same lock-free map fetch with zero allocations.
var emptyPlan = &typePlan{}

// typePlan stores the immutable hook list and walk metadata for one struct type.
type typePlan struct {
	hooks       []hook
	walk        []reflect.StructField
	usesContext bool
	rootType    reflect.Type
	rootPtrType reflect.Type
	rootPtrKey  unsafe.Pointer
}

// pathStep encodes one struct field hop and any intermediate pointer types to dereference or allocate.
type pathStep struct {
	offset   uintptr
	ptrElems []reflect.Type
}

// hook represents one discovered embedded method with a single uniform invoke closure.
type hook struct {
	method      reflect.Method
	ptrRecv     bool
	name        string
	field       reflect.StructField
	path        []int
	bindings    []binding
	usesContext bool
	hasStatus   bool

	// Precomputed layout and compact {ptr, iface} mini-ABI metadata (fnPtr == nil uses reflect fallback).
	direct     bool
	recvOffset uintptr
	steps      []pathStep
	recvType   reflect.Type
	recvPtrKey unsafe.Pointer
	fnPtr      unsafe.Pointer
	shape      uint16
}

// binding describes one parameter source and its optional mini-ABI conversion strategy.
type binding struct {
	kind      argKind
	index     int
	address   bool
	asReflect bool

	// Precomputed ABI conversion metadata populated by compileHook.
	conv       argConv
	offset     uintptr
	fixedWord0 uintptr
	srcTypeKey unsafe.Pointer
	itabs      *itabCache
}

// scan discovers hooks in declaration order for owner = ancestors[len(ancestors)-1].
func (r *MethodRegistry[F]) scan(p *typePlan, ancestors []reflect.Type, prefix []int, parentName string) {
	owner := ancestors[len(ancestors)-1]
	for i := range owner.NumField() {
		field := owner.Field(i)

		tag := field.Tag.Get("embedder")
		if tag == "-" || (r.onlyDirect && field.Type.Kind() == reflect.Pointer && tag != "initptr") {
			continue
		}

		typ := indirectType(field.Type)
		if typ == nil || typ.Kind() == reflect.Interface || slices.Contains(ancestors, typ) {
			continue
		}

		if !r.acl.TypeShallow(context.Background(), field.Type) {
			continue
		}

		path := slices.Concat(prefix, field.Index)
		name := field.Name
		if parentName != "" {
			name = parentName + "." + name
		}

		start := len(p.hooks)
		if h, ok := r.findHook(typ, ancestors); ok {
			h.field = field
			h.path = path
			h.name = name
			r.compileHook(ancestors, &h)
			p.hooks = append(p.hooks, h)
			p.usesContext = p.usesContext || h.usesContext
		}

		walkIdx := len(p.walk)
		field.Index = path
		p.walk = append(p.walk, field)
		if typ.Kind() == reflect.Struct && !isBoundaryType(typ) {
			r.scan(p, append(ancestors, typ), path, name)
		}
		if start == len(p.hooks) {
			p.walk = p.walk[:walkIdx]
		}
	}
}

func (r *MethodRegistry[F]) findHook(typ reflect.Type, ancestors []reflect.Type) (hook, bool) {
	var invalid reflect.Method
	for _, name := range r.names(typ) {
		method, ok := typ.MethodByName(name)
		if !ok {
			method, ok = reflect.PointerTo(typ).MethodByName(name)
		}
		if !ok {
			continue
		}

		_, preferred := r.preferred[methodKey{typ: typ, name: name}]
		if !preferred && typ.Kind() == reflect.Struct && hasEmbeddedSignature(typ, method) {
			continue
		}

		bindings, ok := r.matchArguments(method.Type, ancestors)
		if !ok {
			continue
		}

		hasStatus, ok := r.matchResults(method.Type)
		if !ok || method.Type.IsVariadic() {
			if invalid.Type == nil {
				invalid = method
			}
			continue
		}

		h := hook{
			method:    method,
			ptrRecv:   method.Type.In(0).Kind() == reflect.Pointer,
			bindings:  bindings,
			hasStatus: hasStatus,
		}
		for _, b := range bindings {
			if b.kind == argContext {
				h.usesContext = true
				break
			}
		}
		return h, true
	}

	if invalid.Type != nil {
		panic(fmt.Sprintf("embedders: invalid hook %v.%s (%v) for registry signature %v", typ, invalid.Name, invalid.Type, r.signature))
	}
	return hook{}, false
}

func (r *MethodRegistry[F]) matchArguments(method reflect.Type, ancestors []reflect.Type) ([]binding, bool) {
	n := method.NumIn() - 1
	if n > len(r.arguments) {
		return nil, false
	}

	bindings := make([]binding, n)
	failed := make([]bool, len(r.arguments)*(n+1))

	var match func(optIdx, paramIdx int) bool
	match = func(optIdx, paramIdx int) bool {
		if optIdx == len(r.arguments) {
			return paramIdx == n
		}
		state := optIdx*(n+1) + paramIdx
		if failed[state] {
			return false
		}

		spec := r.arguments[optIdx]
		if paramIdx < n {
			if b, ok := spec.bind(method.In(paramIdx+1), ancestors); ok && match(optIdx+1, paramIdx+1) {
				bindings[paramIdx] = b
				return true
			}
		}
		if spec.optional && match(optIdx+1, paramIdx) {
			return true
		}
		failed[state] = true
		return false
	}
	return bindings, match(0, 0)
}

func (s argSpec) bind(target reflect.Type, ancestors []reflect.Type) (binding, bool) {
	b := binding{kind: s.kind, index: s.index}
	switch s.kind {
	case argContext:
		return b, target == contextType

	case argAncestor:
		b.index = len(ancestors) - s.index
		if b.index < 0 {
			return b, false
		}
		b.asReflect = target == reflectValueType
		ancType := ancestors[b.index]
		for _, src := range [...]reflect.Type{reflect.PointerTo(ancType), ancType} {
			if src.AssignableTo(s.typ) && (b.asReflect || src.AssignableTo(target)) {
				b.address = src.Kind() == reflect.Pointer
				return b, true
			}
		}
		return b, false

	default:
		return b, s.typ.AssignableTo(target)
	}
}

func (r *MethodRegistry[F]) matchResults(method reflect.Type) (hasStatus, ok bool) {
	dataCount := r.signature.NumOut()
	if r.hasStatus {
		dataCount--
	}
	if method.NumOut() < dataCount || method.NumOut() > dataCount+1 {
		return false, false
	}
	for i := range dataCount {
		if !method.Out(i).AssignableTo(r.signature.Out(i)) {
			return false, false
		}
	}
	hasStatus = method.NumOut() > dataCount
	return hasStatus, !hasStatus || method.Out(dataCount).AssignableTo(errorType)
}

func hasEmbeddedSignature(typ reflect.Type, method reflect.Method) bool {
	ptrRecv := method.Type.In(0).Kind() == reflect.Pointer
	for i := range typ.NumField() {
		field := typ.Field(i)
		if !field.Anonymous {
			continue
		}
		embedded := field.Type
		recvOffset := 1
		if embedded.Kind() == reflect.Interface {
			recvOffset = 0
		} else if ptrRecv && embedded.Kind() != reflect.Pointer {
			embedded = reflect.PointerTo(embedded)
		}
		if cand, ok := embedded.MethodByName(method.Name); ok && sameSignature(method.Type, cand.Type, recvOffset) {
			return true
		}
	}
	return false
}

func sameSignature(outer, inner reflect.Type, innerRecv int) bool {
	if outer.NumIn()-1 != inner.NumIn()-innerRecv ||
		outer.NumOut() != inner.NumOut() ||
		outer.IsVariadic() != inner.IsVariadic() {
		return false
	}
	for i := range outer.NumIn() - 1 {
		if outer.In(i+1) != inner.In(i+innerRecv) {
			return false
		}
	}
	for i := range outer.NumOut() {
		if outer.Out(i) != inner.Out(i) {
			return false
		}
	}
	return true
}

func isBoundaryType(typ reflect.Type) bool {
	return typ.Implements(boundaryType) ||
		(typ.Kind() != reflect.Pointer && reflect.PointerTo(typ).Implements(boundaryType))
}

func indirectType(typ reflect.Type) reflect.Type {
	for typ != nil && typ.Kind() == reflect.Pointer {
		next := typ.Elem()
		if next.Kind() == reflect.Pointer && next.Name() != "" {
			seen := map[reflect.Type]bool{typ: true}
			for next.Kind() == reflect.Pointer {
				if seen[next] {
					return nil
				}
				seen[next] = true
				next = next.Elem()
			}
			return next
		}
		typ = next
	}
	return typ
}
