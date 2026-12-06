package embedders

import (
	"context"
	"fmt"
	"reflect"
	"slices"

	"github.com/Nigel2392/versatile/acl"
)

// Cache the reflected types used by argument injection and result matching.
var (
	contextType      = reflect.TypeFor[context.Context]()
	errorType        = reflect.TypeFor[error]()
	reflectValueType = reflect.TypeFor[reflect.Value]()
	structFieldType  = reflect.TypeFor[reflect.StructField]()
	boundaryType     = reflect.TypeFor[Boundary]()
)

// An argKind selects how invocation obtains a hook argument.
type argKind uint8

const (
	callArg argKind = iota
	contextArg
	ancestorArg
	fieldArg
	rootFieldArg
)

// An argument describes a potential binding before a hook is selected.
type argument struct {
	kind     argKind
	typ      reflect.Type
	optional bool
	index    int // Caller argument index or distance to an ancestor.
}

// Option configures field discovery, method lookup, or a parameter in the hook signature.
type Option struct {
	names      func(reflect.Type) []string
	arg        argument
	prefer     methodKey
	onlyDirect *bool
	acl        *acl.AllowList
}

// A methodKey distinguishes a preferred hook by its dereferenced field type.
type methodKey struct {
	typ  reflect.Type
	name string
}

// Names tries the given method names in order on each embedded field type.
func Names(names ...string) Option {
	// Copy the order so changes to the caller's slice cannot alter discovery.
	names = slices.Clone(names)

	return NamesFunc(func(reflect.Type) []string { return names })
}

// NamesFunc configures a function that returns method names for each field's non-pointer type.
// Registration selects the first hook with compatible parameters and results.
// When an anonymous field exposes the same signature, registration follows the embedded field.
// [PreferMethod] can select an outer method in that case.
func NamesFunc(names func(reflect.Type) []string) Option {
	// Discovery needs a resolver even when it returns an empty name list.
	if names == nil {
		panic("embedders: nil method name function")
	}

	// Save the callback for discovery.
	// Register runs it under the write lock, and the resulting plan caches its selection.
	return Option{names: names}
}

// OnlyDirectEmbedders skips pointer fields and their descendants when enabled.
// A field tagged embedder:"initptr" permits traversal through that field only.
// Passing false restores the default pointer traversal.
func OnlyDirectEmbedders(enabled bool) Option {
	return Option{onlyDirect: &enabled}
}

// ACL overrides the allowlist used during discovery to skip disallowed field types.
// By default, registries use [OK].
func ACL(list acl.AllowList) Option {
	return Option{acl: &list}
}

// PreferMethod selects the method on T even if an anonymous field exposes the same signature.
// Use it for an outer method that overrides an embedded hook.
// The name must also be included in [Names] or [NamesFunc].
func PreferMethod[T any](name string) Option {
	// Discovery checks preferences against the underlying field type.
	typ := indirectType(reflect.TypeFor[T]())
	if typ == nil || typ.Kind() != reflect.Struct || name == "" {
		panic("embedders: PreferMethod requires a struct type and method name")
	}

	return Option{prefer: methodKey{typ: typ, name: name}}
}

// Arg supplies the next Call argument to the hook.
// If optional is true, the hook can omit this parameter.
// Call always requires the argument.
func Arg(optional bool, typ reflect.Type) Option {
	// Matching needs a reflected type to check F's input and the hook parameter.
	if typ == nil {
		panic("embedders: nil argument type")
	}

	return Option{arg: argument{kind: callArg, typ: typ, optional: optional}}
}

// ContextArg supplies the next [MethodRegistry.Call] argument as a context carrying [RootContext] for the hook.
// If optional is true, the hook can omit the parameter.
// The caller still supplies the context.
func ContextArg(optional bool) Option {
	// Mark context separately so invocation can attach root metadata.
	return Option{arg: argument{kind: contextArg, typ: contextType, optional: optional}}
}

// An EmbedSource supplies a hook parameter from the registered struct.
type EmbedSource interface {
	embedArgument() argument
}

type ancestorSource struct {
	typ    reflect.Type
	levels int
}

func (s ancestorSource) embedArgument() argument {
	// Registration translates this relative level into a root-relative path.
	return argument{kind: ancestorArg, typ: s.typ, index: s.levels}
}

// Ascend supplies an enclosing struct at the given distance.
// One level selects the direct parent, two levels selects its parent, and so on.
// Either the ancestor's pointer or its value must be assignable to T.
// A hook can request a [reflect.Value] of the selected ancestor.
func Ascend[T any](levels int) EmbedSource {
	// An ancestor path starts at the receiver field's immediate parent.
	if levels < 1 {
		panic("embedders: Ascend requires at least one level")
	}

	return ancestorSource{typ: reflect.TypeFor[T](), levels: levels}
}

type fieldSource argKind

func (s fieldSource) embedArgument() argument {
	// Both field sources return the same type and differ in index origin.
	return argument{kind: argKind(s), typ: structFieldType}
}

const (
	// STRUCT_FIELD supplies the field as if obtained from its direct parent's type.
	STRUCT_FIELD = fieldSource(fieldArg)
	// ROOT_STRUCT_FIELD supplies the field with an index path from the root.
	ROOT_STRUCT_FIELD = fieldSource(rootFieldArg)
)

// EmbedValue supplies a parameter from the struct instead of a Call argument.
// If optional is true, the hook can omit this parameter.
func EmbedValue(optional bool, source EmbedSource) Option {
	// A source identifies which part of the model will supply the argument.
	if source == nil {
		panic("embedders: nil embedded argument source")
	}

	// Copy the source's argument so optionality belongs to this option.
	arg := source.embedArgument()
	arg.optional = optional
	return Option{arg: arg}
}

// Registry creates a registry for the function signature F.
// Use one [Names] or [NamesFunc] option to select hooks.
// The remaining options describe hook parameters in order.
// Each input of F must have a corresponding [Arg] or [ContextArg] option, and [EmbedValue] options supply additional parameters.
// [OnlyDirectEmbedders] controls which pointer fields discovery follows.
// [PreferMethod] options can select outer methods that override embedded hooks.
// Hooks return the data results of F in order.
// A final error result of F represents status.
// Each hook may return an additional error as status.
func Registry[F any](options ...Option) *MethodRegistry[F] {
	return newRegistry[F](reflect.TypeFor[F](), options)
}

// ReflectRegistry creates a registry from a function type determined at runtime.
// The signature and options follow the same rules as [Registry].
// Func and Collect return functions of the configured type as any values.
func ReflectRegistry(signature reflect.Type, options ...Option) *MethodRegistry[any] {
	return newRegistry[any](signature, options)
}

func newRegistry[F any](signature reflect.Type, options []Option) *MethodRegistry[F] {
	// Bound functions use reflection and fixed positional argument bindings.
	if signature == nil || signature.Kind() != reflect.Func || signature.IsVariadic() {
		panic("embedders: registry signature must be a non-variadic function")
	}

	// Prepare return metadata once.
	// A final error is status and the remaining results are data positions that every selected hook must supply.
	r := &MethodRegistry[F]{
		signature:   signature,
		acl:         OK,
		zeroResults: make([]reflect.Value, signature.NumOut()),
		hasStatus:   signature.NumOut() > 0 && signature.Out(signature.NumOut()-1) == errorType,
	}
	for i := range r.zeroResults {
		r.zeroResults[i] = reflect.Zero(signature.Out(i))
	}

	for _, option := range options {
		// Keep traversal policy separate from hook parameters because it applies to every field visited during registration.
		if option.onlyDirect != nil {
			r.onlyDirect = *option.onlyDirect
			continue
		}
		if option.acl != nil {
			r.acl = *option.acl
			continue
		}

		// Keep a single resolver so hook name priority is explicit.
		if option.names != nil {
			if r.names != nil {
				panic("embedders: multiple method name options")
			}
			r.names = option.names
			continue
		}

		// Record explicit outer hook preferences independently of arguments.
		if option.prefer.typ != nil {
			if r.preferred == nil {
				r.preferred = make(map[methodKey]struct{})
			}
			r.preferred[option.prefer] = struct{}{}
			continue
		}

		// Only caller-supplied options consume inputs from F.
		// Keep every argument option in order for matching hook parameters.
		arg := option.arg
		if arg.kind == callArg || arg.kind == contextArg {
			arg.index = len(r.inputs)
			if arg.index >= signature.NumIn() || signature.In(arg.index) != arg.typ {
				panic(fmt.Sprintf("embedders: argument %d (%v) does not match registry signature %v", arg.index+1, arg.typ, signature))
			}
			r.inputs = append(r.inputs, arg)
		}
		r.arguments = append(r.arguments, arg)
	}

	// Check completeness after processing the options so missing name and argument definitions fail before registration or invocation.
	if r.names == nil {
		panic("embedders: missing method names")
	}
	if len(r.inputs) != signature.NumIn() {
		panic(fmt.Sprintf("embedders: registry signature %v requires %d caller argument options, got %d", signature, signature.NumIn(), len(r.inputs)))
	}

	return r
}
