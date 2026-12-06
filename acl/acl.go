// Package acl provides concurrency-safe type and value allowlists for reflection walkers.
package acl

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"sync"

	gc "github.com/Nigel2392/goldcrest"
	"github.com/Nigel2392/versatile/bitcheck"
)

const (
	_typCheckIdentifier = "versatile.acl.AllowedType"
	_valCheckIdentifier = "versatile.acl.AllowedValue"
)

// UNKNOWN_FLAG_FALLBACK is returned when no registered rule matches a type or value.
const UNKNOWN_FLAG_FALLBACK = true

type allowFlag int8

const (
	_false   allowFlag = -1
	_unknown allowFlag = 0
	_true    allowFlag = 1
)

type actionFlag = bitcheck.Flag

const (
	af_none     actionFlag = iota
	af_setCache actionFlag = 1 << iota
	af_deep
)

type (
	// CheckTypeFunc returns true to disallow the given type.
	CheckTypeFunc = func(context.Context, reflect.Type) bool

	// CheckValueFunc returns true to disallow the given value and type.
	CheckValueFunc = func(context.Context, reflect.Value, reflect.Type) bool

	// CheckFunc constrains the check functions accepted by [AllowList.Check].
	CheckFunc interface {
		CheckValueFunc | CheckTypeFunc
	}

	allowListState struct {
		mu           sync.RWMutex
		hooks        gc.HookRegistry
		knownTypes   map[reflect.Type]allowFlag
		shallowTypes map[reflect.Type]allowFlag
	}

	// AllowList caches and evaluates type and value disallow rules.
	// A zero AllowList allows all valid values and types until [AllowList.Check] registers rules.
	AllowList struct {
		state *allowListState
	}
)

// OK is the default allowlist blocking common non-copyable synchronization primitives.
var OK = DefaultAllowList()

func flagBool(flag allowFlag) bool {
	if flag == 0 {
		return UNKNOWN_FLAG_FALLBACK
	}
	return flag > 0
}

func newAllowListState() *allowListState {
	return &allowListState{
		hooks:        make(gc.HookRegistry),
		knownTypes:   make(map[reflect.Type]allowFlag),
		shallowTypes: make(map[reflect.Type]allowFlag),
	}
}

// NewAllowList returns an empty allowlist with no registered disallow rules.
func NewAllowList() AllowList {
	return AllowList{
		state: newAllowListState(),
	}
}

// DefaultAllowList returns an allowlist preconfigured to disallow standard sync primitives.
func DefaultAllowList() AllowList {
	list := NewAllowList()
	list.Check(CheckDisallowIface[sync.Locker])
	list.Check(CheckDisallowType[sync.Cond])
	list.Check(CheckDisallowType[sync.Map])
	list.Check(CheckDisallowType[sync.Once])
	list.Check(CheckDisallowType[sync.Pool])
	list.Check(CheckDisallowType[sync.WaitGroup])
	return list
}

// CheckDisallowIface returns true if t (or *t when t is not a pointer) implements TYPE.
func CheckDisallowIface[TYPE any](_ context.Context, t reflect.Type) bool {
	disallowed := reflect.TypeFor[TYPE]()
	return t.Implements(disallowed) ||
		(t.Kind() != reflect.Pointer &&
			reflect.PointerTo(t).Implements(disallowed))
}

// CheckDisallowType returns true if t matches, is assignable to, or is convertible to TYPE.
func CheckDisallowType[TYPE any](_ context.Context, t reflect.Type) bool {
	disallowed := reflect.TypeFor[TYPE]()
	return t == disallowed || t.AssignableTo(disallowed) || t.ConvertibleTo(disallowed)
}

// CheckDisallowKind returns true if t has the same [reflect.Kind] as TYPE.
func CheckDisallowKind[TYPE any](_ context.Context, t reflect.Type) bool {
	return t.Kind() == reflect.TypeFor[TYPE]().Kind()
}

// CheckDisallowPkg returns a [CheckTypeFunc] that disallows types declared in any of pkgPaths.
func CheckDisallowPkg(pkgPaths ...string) CheckTypeFunc {
	pkgs := slices.Clone(pkgPaths)
	return func(_ context.Context, t reflect.Type) bool {
		pkg := t.PkgPath()
		return pkg != "" && slices.Contains(pkgs, pkg)
	}
}

// Check registers a disallow rule on the allowlist.
// The function must return true to block.
func (a *AllowList) Check[FUNC CheckFunc](fn FUNC) {
	if a.state == nil {
		a.state = newAllowListState()
	}

	a.state.mu.Lock()
	defer a.state.mu.Unlock()

	switch any(fn).(type) {
	case CheckTypeFunc:
		a.state.hooks.Register(_typCheckIdentifier, 0, fn)
	case CheckValueFunc:
		a.state.hooks.Register(_valCheckIdentifier, 0, fn)
	}

	clear(a.state.knownTypes)
	clear(a.state.shallowTypes)
}

// Type reports whether t (including its element types and struct fields) is allowed.
func (a AllowList) Type(ctx context.Context, t reflect.Type) bool {
	if t == nil {
		return false
	}
	if a.state == nil {
		return UNKNOWN_FLAG_FALLBACK
	}

	a.state.mu.RLock()
	allows, ok := a.state.knownTypes[t]
	a.state.mu.RUnlock()
	if ok && allows != _unknown {
		return flagBool(allows)
	}

	a.state.mu.Lock()
	defer a.state.mu.Unlock()

	flag := a.allowsType(ctx, t, af_setCache|af_deep, nil, a.state.knownTypes)
	return flagBool(flag)
}

// TypeShallow reports whether t (unwrapping pointers, slices, arrays, and maps,
// but without descending into struct fields) is allowed.
func (a AllowList) TypeShallow(ctx context.Context, t reflect.Type) bool {
	if t == nil {
		return false
	}
	if a.state == nil {
		return UNKNOWN_FLAG_FALLBACK
	}

	a.state.mu.RLock()
	allows, ok := a.state.shallowTypes[t]
	a.state.mu.RUnlock()
	if ok && allows != _unknown {
		return flagBool(allows)
	}

	a.state.mu.Lock()
	defer a.state.mu.Unlock()

	flag := a.allowsType(ctx, t, af_setCache, nil, a.state.shallowTypes)
	return flagBool(flag)
}

// Value reports whether val is allowed by both type and value rules.
func (a AllowList) Value(ctx context.Context, val reflect.Value) (allows bool) {
	if val.Kind() == reflect.Invalid {
		return false
	}
	if a.state == nil {
		return UNKNOWN_FLAG_FALLBACK
	}

	for (val.Kind() == reflect.Pointer || val.Kind() == reflect.Interface) && !val.IsNil() {
		val = val.Elem()
	}

	if val.Kind() == reflect.Interface && val.IsNil() {
		return true
	}

	typ := val.Type()

	a.state.mu.Lock()
	defer a.state.mu.Unlock()

	fL := a.state.hooks.Get[CheckValueFunc](_valCheckIdentifier)
	flag := a.allowsValue(ctx, typ, val, fL)
	switch flag {
	case _false:
		a.state.knownTypes[typ] = _false
		allows = false

	case _true:
		a.state.knownTypes[typ] = _true
		allows = true

	case _unknown:
		allows = UNKNOWN_FLAG_FALLBACK

	default:
		panic(fmt.Sprintf("unknown flag %d, must be -1, 0 or 1", flag))
	}

	return allows
}

func (a AllowList) allowsType(
	ctx context.Context,
	t reflect.Type,
	flags actionFlag,
	fL []CheckTypeFunc,
	cache map[reflect.Type]allowFlag,
) allowFlag {
	var seen map[reflect.Type]struct{}

checkTypes:
	if t.Kind() == reflect.Interface && t.NumMethod() == 0 {
		return _unknown // literal any, cannot be sure
	}

	if allows, ok := cache[t]; ok && allows != _unknown {
		return allows
	}

	if fL == nil {
		fL = a.state.hooks.Get[CheckTypeFunc](_typCheckIdentifier)
	}

	if len(fL) == 0 {
		return _unknown
	}

	for _, check := range fL {
		if check(ctx, t) { // always cache blocked types, even interfaces
			cache[t] = _false
			return _false
		}
	}

	switch t.Kind() {
	case reflect.Pointer:
		if seen == nil {
			seen = make(map[reflect.Type]struct{}, 4)
		}
		if _, visited := seen[t]; visited {
			return _true
		}
		seen[t] = struct{}{}
		t = t.Elem()
		goto checkTypes

	case reflect.Slice, reflect.Array:
		t = t.Elem()
		goto checkTypes

	case reflect.Map:
		if flag := a.allowsType(ctx, t.Key(), flags, fL, cache); flag == _false {
			cache[t] = _false
			return _false
		}
		if flag := a.allowsType(ctx, t.Elem(), flags, fL, cache); flag == _false {
			cache[t] = _false
			return _false
		}

	case reflect.Struct:
		if !flags.Is(af_deep) {
			return _unknown
		}

		for index := range t.NumField() {
			typ := t.Field(index).Type
			v, ok := cache[typ]
			if !ok {
				cache[typ] = _unknown
				v = a.allowsType(ctx, typ, flags, fL, cache)
			}
			if v == _false {
				cache[t] = _false
				return _false
			}
		}
	}

	if flags.Is(af_setCache) && t.Kind() != reflect.Interface {
		cache[t] = _true
	}

	return _true
}

func (a AllowList) allowsValue(
	ctx context.Context,
	typ reflect.Type,
	val reflect.Value,
	fL []CheckValueFunc,
) allowFlag {
	orig := typ

checkValue:
	if allows, ok := a.state.knownTypes[typ]; ok {
		return allows
	}

	for _, check := range fL {
		if check(ctx, val, typ) {
			a.state.knownTypes[orig] = _false
			return _false
		}
	}

	if !(typ.Kind() == reflect.Interface && typ.NumMethod() == 0) {
		if flag := a.allowsType(ctx, typ, af_none, nil, a.state.knownTypes); flag < 0 {
			return _false
		}
	}

	var flag allowFlag
	switch val.Kind() {
	case reflect.Array, reflect.Slice:
		flag = a.allowsType(ctx, typ.Elem(), af_none, nil, a.state.knownTypes)

	case reflect.Pointer:
		typ = typ.Elem()
		val = val.Elem()
		goto checkValue

	case reflect.Interface:
		if !val.IsNil() {
			val = val.Elem()
			typ = val.Type()
			goto checkValue
		}
		flag = a.allowsType(ctx, typ, af_none, nil, a.state.knownTypes)

	case reflect.Struct:
		for i := range val.NumField() {
			v := val.Field(i)
			vt := v.Type()

			if cached, ok := a.state.knownTypes[vt]; ok {
				if cached == _false {
					a.state.knownTypes[typ] = _false
					a.state.knownTypes[orig] = _false
					return _false
				}
				if cached == _true {
					continue
				}
			}

			if inner := a.allowsValue(ctx, vt, v, fL); inner == _false {
				a.state.knownTypes[vt] = _false
				a.state.knownTypes[typ] = _false
				a.state.knownTypes[orig] = _false
				return _false
			}
		}
		flag = _true

	default:
		flag = _true
	}

	if flag != _unknown && !(typ.Kind() == reflect.Interface && typ.NumMethod() == 0) {
		a.state.knownTypes[orig] = flag
	}

	return flag
}
