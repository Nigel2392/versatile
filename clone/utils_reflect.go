package clone

import (
	"reflect"
	"unsafe"
)

type value struct {
	abiType unsafe.Pointer
	ptr     unsafe.Pointer
	flag    reflect.Kind
}

func getCacheKey(v reflect.Value) uintptr {
	op := *(*value)(unsafe.Pointer(&v))
	var ptr uintptr
	switch v.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Chan, reflect.UnsafePointer:
		ptr = v.Pointer()
	default:
		ptr = uintptr(op.ptr)
	}
	return ptr ^ (uintptr(op.abiType) * 0x9e3779b97f4a7c15)
}

func newMapFromPtr(typ reflect.Type, ptr unsafe.Pointer) reflect.Value {
	// creates a valid nil map.
	v := reflect.New(typ)
	// cast with our cached *hmap pointer.
	*(*unsafe.Pointer)(v.UnsafePointer()) = ptr

	return v.Elem()
}
