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

// MethodRegistry caches the hooks of each registered struct type.
// Create one with [Registry].
// Its methods can be used concurrently on separate objects.
type MethodRegistry[F any] struct {
	// Apply discovery rules during registration so invocation can use the resulting plan directly.
	names      func(reflect.Type) []string
	preferred  map[methodKey]struct{}
	onlyDirect bool
	acl        acl.AllowList

	// Keep caller inputs separate from hook parameters because the registry supplies some hook parameters directly from the object.
	inputs    []argument
	arguments []argument

	// Bound functions use the signature and precomputed zero values to return correctly typed results even when no hook runs.
	signature   reflect.Type
	zeroResults []reflect.Value
	hasStatus   bool

	// Writers share discoveries across pointer forms and remember misses.
	mu         sync.Mutex
	registered map[reflect.Type]*plan

	// Readers use an immutable snapshot.
	// A nil snapshot is the fast path for registries with no hooks, including registries with only negative entries.
	plans atomic.Pointer[map[unsafe.Pointer]*plan]
}

// A plan stores ordered hooks and walk metadata so inspection and invocation can reuse discovery.
type plan struct {
	hooks       []hook
	walk        []reflect.StructField
	usesContext bool
}

type hook struct {
	// Keep the method and its name path for invocation and error context.
	method reflect.Method
	name   string

	// Keep both index forms because metadata may be relative to the direct parent or to the root.
	field reflect.StructField
	path  []int

	// Record injection and results at registration so calls can reuse them.
	bindings    []binding
	usesContext bool
	hasStatus   bool
}

// A binding identifies a source and the form in which the hook receives it.
type binding struct {
	kind      argKind
	index     int // Caller argument index or ancestor's path depth.
	address   bool
	asReflect bool
}

// Register discovers hooks on the fields of obj's struct type.
// A typed nil pointer, a [reflect.Type], or a [reflect.Value] can also identify the type.
// Registration traverses named and anonymous fields, skips fields tagged embedder:"-"
// and types disallowed by the registry's [ACL] (default [OK]), and stops subfield
// traversal at types implementing [Boundary].
// Repeated registrations of a type reuse the original result.
// Publishing a new lookup key copies the current cache.
func (r *MethodRegistry[F]) Register(obj any) {
	// Read type information from the prototype.
	// The underlying struct shares discovery across pointer forms, and the exact type keys lookup.
	var inputType reflect.Type
	switch value := obj.(type) {
	case reflect.Type:
		inputType = value
	case reflect.Value:
		if value.IsValid() {
			inputType = value.Type()
		}
	default:
		inputType = reflect.TypeOf(obj)
	}

	typ := indirectType(inputType)
	if typ == nil || typ.Kind() != reflect.Struct {
		return
	}

	// Hold the write lock through discovery and publication so concurrent registrations reuse the result, including an empty discovery.
	r.mu.Lock()
	defer r.mu.Unlock()

	p, found := r.registered[typ]
	if !found {
		// Build a private plan before publishing it so a failed discovery leaves the registry's existing plans usable.
		p = &plan{}
		r.scan(p, []reflect.Type{typ}, nil, "")

		if len(p.hooks) == 0 {
			// Cache the miss without adding it to the read snapshot.
			p = nil
		}
		if r.registered == nil {
			r.registered = make(map[reflect.Type]*plan)
		}
		r.registered[typ] = p
	}

	// An empty discovery needs no lookup entries.
	if p == nil {
		return
	}

	// Clone a published snapshot only when a new key needs to be added.
	// Readers may still be using the existing map.
	key := typeKey(inputType)
	current := r.plans.Load()
	var plans map[unsafe.Pointer]*plan
	if current == nil {
		plans = make(map[unsafe.Pointer]*plan, 2)
	} else {
		if (*current)[key] != nil {
			return
		}
		plans = maps.Clone(*current)
	}

	// Publish the new keys together so readers see a complete plan for every registered form of the model.
	plans[key] = p
	plans[typeKey(typ)] = p
	plans[typeKey(reflect.PointerTo(typ))] = p
	r.plans.Store(&plans)
}

// Count reads the cached hook count with a lookup and a length read.
// An empty cache returns before inspecting obj's type.
func (r *MethodRegistry[F]) Count(obj any) int {
	// Count cached hook paths, including those whose fields are currently nil.
	if p := r.planFor(obj); p != nil {
		return len(p.hooks)
	}
	return 0
}

// Walk visits the fields that lead to registered hooks in declaration order.
// Depth zero is a direct field of obj.
// Field indexes are relative to obj.
// Walk returns true if the callback stops the walk.
// A miss returns after lookup.
// A hit copies one index per visited field.
func (r *MethodRegistry[F]) Walk(obj any, visit func(depth int, field reflect.StructField) bool) bool {
	// Walk cached field metadata so a typed nil prototype works too.
	p := r.planFor(obj)
	if p == nil {
		return false
	}

	for _, field := range p.walk {
		// Give each callback an index it can retain or modify.
		field.Index = slices.Clone(field.Index)
		if visit(len(field.Index)-1, field) {
			return true
		}
	}
	return false
}

func (r *MethodRegistry[F]) planFor(obj any) *plan {
	// Skip type inspection when all discoveries so far were empty.
	plans := r.plans.Load()
	if plans == nil {
		return nil
	}

	// Reflected roots use the represented type as the lookup key.
	if value, ok := obj.(reflect.Value); ok {
		if !value.IsValid() {
			return nil
		}
		return (*plans)[typeKey(value.Type())]
	}

	// An empty interface stores its runtime type descriptor in the first word.
	// Using it directly keeps ordinary lookups to a single map read.
	key := *(*unsafe.Pointer)(unsafe.Pointer(&obj))
	return (*plans)[key]
}

func typeKey(typ reflect.Type) unsafe.Pointer {
	// reflect.Type holds the same descriptor used by an ordinary lookup.
	return reflect.ValueOf(typ).UnsafePointer()
}

func indirectType(typ reflect.Type) reflect.Type {
	// Ordinary pointer chains can be unwrapped without tracking visited types.
	for typ != nil && typ.Kind() == reflect.Pointer {
		next := typ.Elem()

		// Start tracking the chain when a defined pointer can lead to a cycle.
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

func (r *MethodRegistry[F]) scan(p *plan, ancestors []reflect.Type, prefix []int, parentName string) {
	owner := ancestors[len(ancestors)-1]
	for i := range owner.NumField() {
		field := owner.Field(i)

		// Check the field before dereferencing so a deeper tag cannot open an untagged pointer boundary.
		tag := field.Tag.Get("embedder")
		if tag == "-" || (r.onlyDirect && field.Type.Kind() == reflect.Pointer && tag != "initptr") {
			continue
		}

		// Check the current path for cycles so sibling fields can share a type.
		typ := indirectType(field.Type)
		if typ == nil || typ.Kind() == reflect.Interface || slices.Contains(ancestors, typ) {
			continue
		}

		// Skip field types disallowed by the ACL before matching hooks or descending into subfields.
		if !r.acl.TypeShallow(context.Background(), field.Type) {
			continue
		}

		// Cache the root-relative index for lookup and the dotted name for errors.
		path := slices.Concat(prefix, field.Index)
		name := field.Name
		if parentName != "" {
			name = parentName + "." + name
		}

		// Append the hook to the private plan before descending so it can prepare nested fields when invoked.
		start := len(p.hooks)
		if h, ok := r.findHook(typ, ancestors); ok {
			h.field, h.path, h.name = field, path, name
			p.hooks = append(p.hooks, h)
			p.usesContext = p.usesContext || h.usesContext
		}

		// Record the parent first so Walk visits it before its descendants.
		walkIndex := len(p.walk)
		field.Index = path
		p.walk = append(p.walk, field)
		if typ.Kind() == reflect.Struct && !isBoundaryType(typ) {
			r.scan(p, append(ancestors, typ), path, name)
		}

		// Keep a branch in Walk only when it contains a hook.
		if start == len(p.hooks) {
			p.walk = p.walk[:walkIndex]
		}
	}
}

func isBoundaryType(typ reflect.Type) bool {
	return typ.Implements(boundaryType) ||
		(typ.Kind() != reflect.Pointer && reflect.PointerTo(typ).Implements(boundaryType))
}

func (r *MethodRegistry[F]) findHook(typ reflect.Type, ancestors []reflect.Type) (hook, bool) {
	var invalid reflect.Method
	for _, name := range r.names(typ) {
		// Try value receivers first.
		// The pointer method set also exposes hooks that require the address of the field.
		method, ok := typ.MethodByName(name)
		if !ok {
			method, ok = reflect.PointerTo(typ).MethodByName(name)
		}
		if !ok {
			continue
		}

		// Give a possible promoted hook to the embedded field so it can receive its own parent and metadata.
		_, preferred := r.preferred[methodKey{typ: typ, name: name}]
		if !preferred && typ.Kind() == reflect.Struct && hasEmbeddedSignature(typ, method) {
			continue
		}

		// Check the actual ancestor types while matching injected parameters.
		bindings, ok := r.matchArguments(method.Type, ancestors)
		if !ok {
			continue
		}

		// Save the first incompatible signature in case no fallback works.
		hasStatus, ok := r.matchResults(method.Type)
		if !ok || method.Type.IsVariadic() {
			if invalid.Type == nil {
				invalid = method
			}
			continue
		}

		// Record context use so invocation can prepare it only when needed.
		h := hook{method: method, bindings: bindings, hasStatus: hasStatus}
		for _, b := range bindings {
			h.usesContext = h.usesContext || b.kind == contextArg
		}
		return h, true
	}

	// Report an invalid candidate only after trying every configured name.
	if invalid.Type != nil {
		panic(fmt.Sprintf("embedders: invalid hook %v.%s (%v) for registry signature %v", typ, invalid.Name, invalid.Type, r.signature))
	}
	return hook{}, false
}

func (r *MethodRegistry[F]) matchResults(method reflect.Type) (hasStatus, matches bool) {
	// Every data position in F is required.
	// A hook can add one status value.
	dataCount := r.signature.NumOut()
	if r.hasStatus {
		dataCount--
	}
	if method.NumOut() < dataCount || method.NumOut() > dataCount+1 {
		return false, false
	}

	// Check assignability in order so the results fit the bound function.
	for i := range dataCount {
		if !method.Out(i).AssignableTo(r.signature.Out(i)) {
			return false, false
		}
	}

	hasStatus = method.NumOut() > dataCount
	return hasStatus, !hasStatus || method.Out(dataCount).AssignableTo(errorType)
}

func hasEmbeddedSignature(typ reflect.Type, method reflect.Method) bool {
	// Compare only anonymous fields because they contribute promoted methods.
	pointer := method.Type.In(0).Kind() == reflect.Pointer
	for i := range typ.NumField() {
		field := typ.Field(i)
		if !field.Anonymous {
			continue
		}

		// A pointer receiver can promote pointer methods from value fields.
		// An interface method's reflected signature omits its receiver.
		embedded := field.Type
		receiver := 1
		if embedded.Kind() == reflect.Interface {
			receiver = 0
		} else if pointer && embedded.Kind() != reflect.Pointer {
			embedded = reflect.PointerTo(embedded)
		}

		// Compare method sets structurally so stripped builds behave the same.
		if candidate, ok := embedded.MethodByName(method.Name); ok &&
			sameSignature(method.Type, candidate.Type, receiver) {
			return true
		}
	}
	return false
}

func sameSignature(outer, inner reflect.Type, receiver int) bool {
	// Compare the signature shape after excluding the receiver positions.
	if outer.NumIn()-1 != inner.NumIn()-receiver ||
		outer.NumOut() != inner.NumOut() || outer.IsVariadic() != inner.IsVariadic() {
		return false
	}

	// Promotion preserves the exact parameter and result types.
	for i := range outer.NumIn() - 1 {
		if outer.In(i+1) != inner.In(i+receiver) {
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

func (r *MethodRegistry[F]) matchArguments(method reflect.Type, ancestors []reflect.Type) ([]binding, bool) {
	// The reflected receiver occupies input zero outside the configured options.
	n := method.NumIn() - 1
	if n > len(r.arguments) {
		return nil, false
	}

	// Prefer an earlier option when the remaining parameters still match.
	// Cache failed states to bound the work when skipping optional arguments.
	bindings := make([]binding, n)
	failed := make([]bool, len(r.arguments)*(n+1))
	var match func(option, parameter int) bool
	match = func(option, parameter int) bool {
		// A complete binding must consume all of the method's parameters.
		if option == len(r.arguments) {
			return parameter == n
		}

		state := option*(n+1) + parameter
		if failed[state] {
			return false
		}

		// Try using the option first, then try omitting it when optional.
		arg := r.arguments[option]
		if parameter < n {
			if b, ok := arg.bind(method.In(parameter+1), ancestors); ok && match(option+1, parameter+1) {
				bindings[parameter] = b
				return true
			}
		}
		if arg.optional && match(option+1, parameter) {
			return true
		}

		failed[state] = true
		return false
	}
	return bindings, match(0, 0)
}

func (a argument) bind(target reflect.Type, ancestors []reflect.Type) (binding, bool) {
	b := binding{kind: a.kind, index: a.index}
	switch a.kind {
	case contextArg:
		// ContextArg prepares a wrapped context for an explicit context parameter.
		return b, target == contextType

	case ancestorArg:
		// Ancestor bindings store path depth measured from the root.
		b.index = len(ancestors) - a.index
		if b.index < 0 {
			return b, false
		}

		// Prefer the live ancestor's address when both forms fit.
		// A reflected parameter still has to satisfy the configured ancestor constraint.
		b.asReflect = target == reflectValueType
		typ := ancestors[b.index]
		for _, source := range [...]reflect.Type{reflect.PointerTo(typ), typ} {
			if source.AssignableTo(a.typ) && (b.asReflect || source.AssignableTo(target)) {
				b.address = source.Kind() == reflect.Pointer
				return b, true
			}
		}
		return b, false

	default:
		// Caller arguments and field metadata follow Go assignment rules.
		return b, a.typ.AssignableTo(target)
	}
}
