// Package embedders2 discovers and invokes methods on fields of structs using a
// single unified hookInvoker engine backed by a compact GC-safe {ptr, iface} mini-ABI
// with an automatic reflection fallback for non-pointer/interface signatures.
//
// Architecture overview:
//   - options.go  — Public option constructors, signature validation, and RootContext helpers.
//   - scan.go     — One-time struct-tree discovery, promotion/ACL checks, and parameter binding.
//   - invoke.go   — All unsafe/ABI logic isolated in one file: compileHook produces one uniform
//                   hookInvoker closure (either compact {ptr, iface} ABI or 25-line reflect fallback).
//   - registry.go — MethodRegistry[F], lock-free snapshot cache with auto-registration and
//                   zero-penalty empty-type sentinel, plus Call/Func/Collect/Walk/Embedders.
package embedders

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"unsafe"

	"github.com/Nigel2392/versatile/acl"
)

// OK is the default allowlist consulted during hook discovery.
var OK = acl.DefaultAllowList()

// Embedded describes a value that accepts its enclosing type chain and field index during explicit registration.
type Embedded interface {
	RegisterTo(ctx context.Context, typeChain []reflect.Type, indexOn []int) error
}

// Boundary marks a struct type whose subfields discovery must not traverse.
type Boundary interface {
	EmbedderBoundary()
}

var (
	contextType      = reflect.TypeFor[context.Context]()
	errorType        = reflect.TypeFor[error]()
	reflectValueType = reflect.TypeFor[reflect.Value]()
	structFieldType  = reflect.TypeFor[reflect.StructField]()
	boundaryType     = reflect.TypeFor[Boundary]()
)

type argKind uint8

const (
	argCall argKind = iota
	argContext
	argAncestor
	argField
	argRootField
)

// argSpec describes one configured option parameter and precomputed validation metadata.
type argSpec struct {
	kind     argKind
	typ      reflect.Type
	optional bool
	index    int

	// Precomputed metadata used by prepareFrame to validate caller inputs without reflect.Value.
	typeKey unsafe.Pointer
	nilable bool
	isAny   bool
	isIface bool
	zeroVal any
	itabs   *itabCache
}

type methodKey struct {
	typ  reflect.Type
	name string
}

// Option configures field discovery, method selection, or a parameter in the hook signature.
type Option struct {
	names      func(reflect.Type) []string
	arg        argSpec
	prefer     methodKey
	onlyDirect *bool
	acl        *acl.AllowList
}

// Names tries the given method names in order on each discovered field type.
func Names(names ...string) Option {
	names = slices.Clone(names)
	return NamesFunc(func(reflect.Type) []string { return names })
}

// NamesFunc configures a resolver returning candidate method names for each field's non-pointer type.
func NamesFunc(names func(reflect.Type) []string) Option {
	if names == nil {
		panic("embedders: nil method name function")
	}
	return Option{names: names}
}

// OnlyDirectEmbedders skips pointer fields and their descendants unless tagged `embedder:"initptr"`.
func OnlyDirectEmbedders(enabled bool) Option {
	return Option{onlyDirect: &enabled}
}

// ACL overrides the allowlist used during discovery. By default registries use [OK].
func ACL(list acl.AllowList) Option {
	return Option{acl: &list}
}

// PreferMethod selects an outer method on T even when an anonymous field exposes the same signature.
func PreferMethod[T any](name string) Option {
	typ := indirectType(reflect.TypeFor[T]())
	if typ == nil || typ.Kind() != reflect.Struct || name == "" {
		panic("embedders: PreferMethod requires a struct type and method name")
	}
	return Option{prefer: methodKey{typ: typ, name: name}}
}

// Arg supplies the next Call argument to the hook.
func Arg(optional bool, typ reflect.Type) Option {
	if typ == nil {
		panic("embedders: nil argument type")
	}
	return Option{arg: argSpec{kind: argCall, typ: typ, optional: optional}}
}

// ContextArg supplies the next Call argument as a context carrying [RootContext] for the hook.
func ContextArg(optional bool) Option {
	return Option{arg: argSpec{kind: argContext, typ: contextType, optional: optional}}
}

// EmbedSource supplies a hook parameter derived from the registered struct rather than Call arguments.
type EmbedSource interface {
	embedArgSpec() argSpec
}

type ancestorSource struct {
	typ    reflect.Type
	levels int
}

func (s ancestorSource) embedArgSpec() argSpec {
	return argSpec{kind: argAncestor, typ: s.typ, index: s.levels}
}

// Ascend supplies an enclosing struct at the given distance (1 = direct parent, 2 = grandparent, ...).
func Ascend[T any](levels int) EmbedSource {
	if levels < 1 {
		panic("embedders: Ascend requires at least one level")
	}
	return ancestorSource{typ: reflect.TypeFor[T](), levels: levels}
}

type fieldSource argKind

func (s fieldSource) embedArgSpec() argSpec {
	return argSpec{kind: argKind(s), typ: structFieldType}
}

const (
	STRUCT_FIELD      = fieldSource(argField)
	ROOT_STRUCT_FIELD = fieldSource(argRootField)
)

// EmbedValue supplies a hook parameter from the struct instead of a Call argument.
func EmbedValue(optional bool, source EmbedSource) Option {
	if source == nil {
		panic("embedders: nil embedded argument source")
	}
	spec := source.embedArgSpec()
	spec.optional = optional
	return Option{arg: spec}
}

type rootContextKey struct{}

// RootValueContext carries a pointer to the outermost struct passed to Call.
type RootValueContext struct {
	context.Context
	Root any
}

func (r *RootValueContext) Value(key any) any {
	if key == (rootContextKey{}) {
		return r
	}
	return r.Context.Value(key)
}

// RootContext returns the root metadata attached by [ContextArg], if present.
func RootContext(ctx context.Context) *RootValueContext {
	root, _ := ctx.Value(rootContextKey{}).(*RootValueContext)
	return root
}

// Registry creates a typed MethodRegistry for hook signature F.
func Registry[F any](options ...Option) *MethodRegistry[F] {
	return newRegistry[F](reflect.TypeFor[F](), options)
}

// ReflectRegistry creates a MethodRegistry from a function type determined at runtime.
func ReflectRegistry(signature reflect.Type, options ...Option) *MethodRegistry[any] {
	return newRegistry[any](signature, options)
}

func newRegistry[F any](signature reflect.Type, options []Option) *MethodRegistry[F] {
	if signature == nil || signature.Kind() != reflect.Func || signature.IsVariadic() {
		panic("embedders: registry signature must be a non-variadic function")
	}

	hasStatus := signature.NumOut() > 0 && signature.Out(signature.NumOut()-1) == errorType
	r := &MethodRegistry[F]{
		signature:   signature,
		acl:         OK,
		zeroResults: make([]reflect.Value, signature.NumOut()),
		hasStatus:   hasStatus,
		hasData:     signature.NumOut() > 1 || (signature.NumOut() == 1 && !hasStatus),
	}
	for i := range r.zeroResults {
		r.zeroResults[i] = reflect.Zero(signature.Out(i))
	}

	for _, opt := range options {
		if opt.onlyDirect != nil {
			r.onlyDirect = *opt.onlyDirect
			continue
		}
		if opt.acl != nil {
			r.acl = *opt.acl
			continue
		}
		if opt.names != nil {
			if r.names != nil {
				panic("embedders: multiple method name options")
			}
			r.names = opt.names
			continue
		}
		if opt.prefer.typ != nil {
			if r.preferred == nil {
				r.preferred = make(map[methodKey]struct{})
			}
			r.preferred[opt.prefer] = struct{}{}
			continue
		}

		spec := opt.arg
		if spec.kind == argCall || spec.kind == argContext {
			spec.index = len(r.inputs)
			if spec.index >= signature.NumIn() || signature.In(spec.index) != spec.typ {
				panic(fmt.Sprintf("embedders: argument %d (%v) does not match registry signature %v", spec.index+1, spec.typ, signature))
			}
			spec.typeKey = typeKey(spec.typ)
			spec.nilable = nilable(spec.typ)
			if spec.typ.Kind() == reflect.Interface {
				if spec.typ.NumMethod() == 0 {
					spec.isAny = true
				} else {
					spec.isIface = true
					spec.itabs = &itabCache{target: spec.typ}
				}
			} else if spec.nilable {
				spec.zeroVal = reflect.Zero(spec.typ).Interface()
			}
			r.inputs = append(r.inputs, spec)
		}
		r.arguments = append(r.arguments, spec)
	}

	if r.names == nil {
		panic("embedders: missing method names")
	}
	if len(r.inputs) != signature.NumIn() {
		panic(fmt.Sprintf("embedders: registry signature %v requires %d caller argument options, got %d", signature, signature.NumIn(), len(r.inputs)))
	}

	return r
}
