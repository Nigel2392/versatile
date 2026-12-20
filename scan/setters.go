package scan

import (
	"database/sql"
	"database/sql/driver"
	"reflect"
	"strconv"
	"time"
	"unsafe"
	"uuid"

	"github.com/Nigel2392/versatile/bitcheck"
	"github.com/Nigel2392/versatile/internal/danger"
	"github.com/Nigel2392/versatile/registry"
	"golang.org/x/exp/constraints"
)

type (
	ScanFlag   = bitcheck.Flag
	timeObject interface{ Time() time.Time }
	ScanFunc   = func(dst reflect.Value, dstT reflect.Type, src reflect.Value, flags ScanFlag) (wasSet bool, err error)
)

var _reg = registry.NewTypeRegistry[ScanFunc](nil, registry.EXACT_IFACE, nil)

const (
	SF_NONE        ScanFlag = 0
	SF_SQL_SCANNER ScanFlag = 1 << iota
	SF_STRCONV
	SF_REFLECTCONV
	SF_NO_REG
	fromScan

	SF_CONVS   = SF_STRCONV | SF_REFLECTCONV
	SF_DEFAULT = SF_SQL_SCANNER | SF_STRCONV | SF_REFLECTCONV

	_flagKindWidth uintptr = 5
	_flagKindMask  uintptr = (1 << _flagKindWidth) - 1
)

func setZero(dstPtr reflect.Value) {
	el := dstPtr.Elem()
	el.Set(reflect.Zero(el.Type()))
}
func parseInt[OUT constraints.Integer](in string, bitSize int) (OUT, error) {
	res, err := strconv.ParseInt(in, 10, bitSize)
	return OUT(res), err
}
func parseUint[OUT constraints.Unsigned](in string, size int) (OUT, error) {
	res, err := strconv.ParseUint(in, 10, size)
	return OUT(res), err
}
func setPtr[OUT any](ptr *OUT, val OUT, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	*ptr = val
	return true, nil
}
func setUnsafePtr[OUT any](ptr unsafe.Pointer, val OUT, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	*(*OUT)(ptr) = val
	return true, nil
}

func Scan[DST any](dstPtr *DST, src any, flags ScanFlag) (wasSet bool, err error) {

	var anyDest = any(dstPtr)
	if v, ok := anyDest.(*interface{}); ok {
		anyDest = *v
	}

	if flags.Is(SF_SQL_SCANNER) {
		if dv, ok := src.(driver.Valuer); ok {
			src, err = dv.Value()
			if err != nil {
				return false, err
			}
		}

		if scanner, ok := anyDest.(sql.Scanner); ok {
			err := scanner.Scan(convertToUniformType(src, reflect.Value{}))
			return err == nil, err
		}
	}

	if src == nil {
		setZero(reflect.ValueOf(dstPtr))
		return true, nil
	}

	switch this := anyDest.(type) {
	case *int:
		switch val := convertToUniformType(src, reflect.Value{}).(type) {
		case int64:
			*this = int(val)
			wasSet = true
		case uint64:
			*this = int(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v int
				v, err = parseInt[int](val, 0)
				wasSet, err = setPtr(this, v, err)
			}
		}

	case *int8:
		switch val := convertToUniformType(src, reflect.Value{}).(type) {
		case int64:
			*this = int8(val)
			wasSet = true
		case uint64:
			*this = int8(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v int8
				v, err = parseInt[int8](val, 8)
				wasSet, err = setPtr(this, v, err)
			}
		}

	case *int16:
		switch val := convertToUniformType(src, reflect.Value{}).(type) {
		case int64:
			*this = int16(val)
			wasSet = true
		case uint64:
			*this = int16(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v int16
				v, err = parseInt[int16](val, 16)
				wasSet, err = setPtr(this, v, err)
			}
		}

	case *int32:
		switch val := convertToUniformType(src, reflect.Value{}).(type) {
		case int64:
			*this = int32(val)
			wasSet = true
		case uint64:
			*this = int32(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v int32
				v, err = parseInt[int32](val, 32)
				wasSet, err = setPtr(this, v, err)
			}
		}

	case *int64:
		switch val := convertToUniformType(src, reflect.Value{}).(type) {
		case int64:
			*this = int64(val)
			wasSet = true
		case uint64:
			*this = int64(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v int64
				v, err = parseInt[int64](val, 64)
				wasSet, err = setPtr(this, v, err)
			}
		}

	case *uint:
		switch val := convertToUniformType(src, reflect.Value{}).(type) {
		case int64:
			*this = uint(val)
			wasSet = true
		case uint64:
			*this = uint(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v uint
				v, err = parseUint[uint](val, 0)
				wasSet, err = setPtr(this, v, err)
			}
		}

	case *uint8:
		switch val := convertToUniformType(src, reflect.Value{}).(type) {
		case int64:
			*this = uint8(val)
			wasSet = true
		case uint64:
			*this = uint8(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v uint8
				v, err = parseUint[uint8](val, 8)
				wasSet, err = setPtr(this, v, err)
			}
		}

	case *uint16:
		switch val := convertToUniformType(src, reflect.Value{}).(type) {
		case int64:
			*this = uint16(val)
			wasSet = true
		case uint64:
			*this = uint16(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v uint16
				v, err = parseUint[uint16](val, 16)
				wasSet, err = setPtr(this, v, err)
			}
		}

	case *uint32:
		switch val := convertToUniformType(src, reflect.Value{}).(type) {
		case int64:
			*this = uint32(val)
			wasSet = true
		case uint64:
			*this = uint32(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v uint32
				v, err = parseUint[uint32](val, 32)
				wasSet, err = setPtr(this, v, err)
			}
		}

	case *uint64:
		switch val := convertToUniformType(src, reflect.Value{}).(type) {
		case int64:
			*this = uint64(val)
			wasSet = true
		case uint64:
			*this = uint64(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v uint64
				v, err = parseUint[uint64](val, 64)
				wasSet, err = setPtr(this, v, err)
			}
		}

	case *uintptr:
		switch val := convertToUniformType(src, reflect.Value{}).(type) {
		case int64:
			*this = uintptr(val)
			wasSet = true
		case uint64:
			*this = uintptr(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v uintptr
				v, err = parseUint[uintptr](val, 0)
				wasSet, err = setPtr(this, v, err)
			}
		}

	case *float32:
		switch val := convertToUniformType(src, reflect.Value{}).(type) {
		case float64:
			*this = float32(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v float64
				v, err = strconv.ParseFloat(val, 32)
				wasSet, err = setPtr(this, float32(v), err)
			}
		}

	case *float64:
		switch val := convertToUniformType(src, reflect.Value{}).(type) {
		case float64:
			*this = val
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v float64
				v, err = strconv.ParseFloat(val, 64)
				wasSet, err = setPtr(this, v, err)
			}
		}

	case *[]byte:
		switch val := src.(type) {
		case []byte:
			*this = val
			wasSet = true
		case string:
			*this = []byte(val)
			wasSet = true
		case []rune:
			*this = []byte(string(val))
			wasSet = true
		}
		if !wasSet {
			switch val := convertToUniformType(src, reflect.Value{}).(type) {
			case []byte:
				*this = val
				wasSet = true
			case string:
				*this = []byte(val)
				wasSet = true
			case []rune:
				*this = []byte(string(val))
				wasSet = true
			}
		}

	case *[]rune:
		switch val := src.(type) {
		case []byte:
			*this = []rune(string(val))
			wasSet = true
		case string:
			*this = []rune(val)
			wasSet = true
		case []rune:
			*this = val
			wasSet = true
		}
		if !wasSet {
			switch val := convertToUniformType(src, reflect.Value{}).(type) {
			case []byte:
				*this = []rune(string(val))
				wasSet = true
			case string:
				*this = []rune(val)
				wasSet = true
			case []rune:
				*this = val
				wasSet = true
			}
		}

	case *string:
		switch val := src.(type) {
		case []byte:
			*this = string(val)
			wasSet = true
		case string:
			*this = val
			wasSet = true
		case []rune:
			*this = string(val)
			wasSet = true
		}
		if !wasSet {
			switch val := convertToUniformType(src, reflect.Value{}).(type) {
			case []byte:
				*this = string(val)
				wasSet = true
			case string:
				*this = val
				wasSet = true
			case []rune:
				*this = string(val)
				wasSet = true
			}
		}

	case *bool:
		switch val := src.(type) {
		case bool:
			*this = val
			wasSet = true
		case int64:
			*this = val != 0
			wasSet = true
		case uint64:
			*this = val != 0
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				*this, err = strconv.ParseBool(val)
				wasSet = true
			}
		}

		if !wasSet {
			switch val := convertToUniformType(src, reflect.Value{}).(type) {
			case bool:
				*this = val
				wasSet = true
			case int64:
				*this = val != 0
				wasSet = true
			case uint64:
				*this = val != 0
				wasSet = true
			case string:
				if flags.Is(SF_STRCONV) {
					*this, err = strconv.ParseBool(val)
					wasSet = true
				}
			}
		}

	case *uuid.UUID:
		switch val := src.(type) {
		case uuid.UUID:
			*this = val
			wasSet = true
		case []byte:
			if len(val) == 16 {
				*this = uuid.UUID(val)
				wasSet = true
			} else if flags.Is(SF_STRCONV) {
				*this, err = uuid.Parse(string(val))
				wasSet = true
			}
		case string:
			if flags.Is(SF_STRCONV) {
				*this, err = uuid.Parse(val)
				wasSet = true
			}
		}
		if !wasSet {
			switch val := convertToUniformType(src, reflect.Value{}).(type) {
			case uuid.UUID:
				*this = val
				wasSet = true
			case []byte:
				if len(val) == 16 {
					*this = uuid.UUID(val)
					wasSet = true
				} else if flags.Is(SF_STRCONV) {
					*this, err = uuid.Parse(string(val))
					wasSet = true
				}
			case string:
				if flags.Is(SF_STRCONV) {
					*this, err = uuid.Parse(val)
					wasSet = true
				}
			}
		}
	}

	if wasSet || err != nil {
		return wasSet, err
	}

	return rScan(reflect.ValueOf(dstPtr), reflect.ValueOf(src), src, flags|fromScan)
}

type value struct {
	typ  uintptr
	_    uintptr
	flag uintptr
}

func RScan(dstPtr reflect.Value, src any, flags ScanFlag) (wasSet bool, err error) {
	if src == nil {
		setZero(dstPtr)
		return true, nil
	}

	srcV := reflect.ValueOf(src)
	if !srcV.IsValid() {
		setZero(dstPtr)
		return true, nil
	}

	return rScan(dstPtr, srcV, src, flags)
}

var sqlScannerType = reflect.TypeFor[sql.Scanner]()

func rScan(dstPtr, srcV reflect.Value, src any, flags ScanFlag) (wasSet bool, err error) {

	var (
		dstElemTyp  reflect.Type
		_dstElemVal = dstPtr.Elem()
		dstElemVal  = *(*value)(unsafe.Pointer(&_dstElemVal))
	)

	if (*value)(unsafe.Pointer(&srcV)).typ == dstElemVal.typ {
		_dstElemVal.Set(srcV)
		return true, nil
	}

	if !flags.Is(fromScan) && flags.Is(SF_SQL_SCANNER) {
		if dv, ok := src.(driver.Valuer); ok {
			src, err = dv.Value()
			if err != nil {
				return false, err
			}
		}

		if dstPtr.Type().Implements(sqlScannerType) {
			err = dstPtr.Interface().(sql.Scanner).Scan(src)
			return err == nil, err
		}
	}

	// Get the raw memory address of the destination
	ptr := dstPtr.UnsafePointer()

	switch (reflect.Kind)(dstElemVal.flag & _flagKindMask) {
	case reflect.Int:
		switch val := convertToUniformType(src, srcV).(type) {
		case int64:
			*(*int)(ptr) = int(val)
			wasSet = true
		case uint64:
			*(*int)(ptr) = int(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v int
				v, err = parseInt[int](val, 0)
				wasSet, err = setUnsafePtr(ptr, v, err)
			}
		}
	case reflect.Int8:
		switch val := convertToUniformType(src, srcV).(type) {
		case int64:
			*(*int8)(ptr) = int8(val)
			wasSet = true
		case uint64:
			*(*int8)(ptr) = int8(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v int8
				v, err = parseInt[int8](val, 8)
				wasSet, err = setUnsafePtr(ptr, v, err)
			}
		}

	case reflect.Int16:
		switch val := convertToUniformType(src, srcV).(type) {
		case int64:
			*(*int16)(ptr) = int16(val)
			wasSet = true
		case uint64:
			*(*int16)(ptr) = int16(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v int16
				v, err = parseInt[int16](val, 16)
				wasSet, err = setUnsafePtr(ptr, v, err)
			}
		}

	case reflect.Int32:
		switch val := convertToUniformType(src, srcV).(type) {
		case int64:
			*(*int32)(ptr) = int32(val)
			wasSet = true
		case uint64:
			*(*int32)(ptr) = int32(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v int32
				v, err = parseInt[int32](val, 32)
				wasSet, err = setUnsafePtr(ptr, v, err)
			}
		}

	case reflect.Int64:
		switch val := convertToUniformType(src, srcV).(type) {
		case int64:
			*(*int64)(ptr) = int64(val)
			wasSet = true
		case uint64:
			*(*int64)(ptr) = int64(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v int64
				v, err = parseInt[int64](val, 64)
				wasSet, err = setUnsafePtr(ptr, v, err)
			}
		}

	case reflect.Uint:
		switch val := convertToUniformType(src, srcV).(type) {
		case int64:
			*(*uint)(ptr) = uint(val)
			wasSet = true
		case uint64:
			*(*uint)(ptr) = uint(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v uint
				v, err = parseUint[uint](val, 0)
				wasSet, err = setUnsafePtr(ptr, v, err)
			}
		}

	case reflect.Uint8:
		switch val := convertToUniformType(src, srcV).(type) {
		case int64:
			*(*uint8)(ptr) = uint8(val)
			wasSet = true
		case uint64:
			*(*uint8)(ptr) = uint8(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v uint8
				v, err = parseUint[uint8](val, 8)
				wasSet, err = setUnsafePtr(ptr, v, err)
			}
		}

	case reflect.Uint16:
		switch val := convertToUniformType(src, srcV).(type) {
		case int64:
			*(*uint16)(ptr) = uint16(val)
			wasSet = true
		case uint64:
			*(*uint16)(ptr) = uint16(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v uint16
				v, err = parseUint[uint16](val, 16)
				wasSet, err = setUnsafePtr(ptr, v, err)
			}
		}

	case reflect.Uint32:
		switch val := convertToUniformType(src, srcV).(type) {
		case int64:
			*(*uint32)(ptr) = uint32(val)
			wasSet = true
		case uint64:
			*(*uint32)(ptr) = uint32(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v uint32
				v, err = parseUint[uint32](val, 32)
				wasSet, err = setUnsafePtr(ptr, v, err)
			}
		}

	case reflect.Uint64:
		switch val := convertToUniformType(src, srcV).(type) {
		case int64:
			*(*uint64)(ptr) = uint64(val)
			wasSet = true
		case uint64:
			*(*uint64)(ptr) = uint64(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v uint64
				v, err = parseUint[uint64](val, 64)
				wasSet, err = setUnsafePtr(ptr, v, err)
			}
		}

	case reflect.Uintptr:
		switch val := convertToUniformType(src, srcV).(type) {
		case int64:
			*(*uintptr)(ptr) = uintptr(val)
			wasSet = true
		case uint64:
			*(*uintptr)(ptr) = uintptr(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v uintptr
				v, err = parseUint[uintptr](val, 0)
				wasSet, err = setUnsafePtr(ptr, v, err)
			}
		}

	case reflect.Float32:
		switch val := convertToUniformType(src, srcV).(type) {
		case float64:
			*(*float32)(ptr) = float32(val)
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v float64
				v, err = strconv.ParseFloat(val, 32)
				wasSet, err = setUnsafePtr(ptr, float32(v), err)
			}
		}

	case reflect.Float64:
		switch val := convertToUniformType(src, srcV).(type) {
		case float64:
			*(*float64)(ptr) = val
			wasSet = true
		case string:
			if flags.Is(SF_STRCONV) {
				var v float64
				v, err = strconv.ParseFloat(val, 64)
				wasSet, err = setUnsafePtr(ptr, v, err)
			}
		}

	case reflect.Slice:
		dstElemTyp = _dstElemVal.Type()
		kind := dstElemTyp.Elem().Kind()
		if kind == reflect.Uint8 {
			switch val := src.(type) {
			case []byte:
				*(*[]byte)(ptr) = val
				wasSet = true
			case []rune:
				*(*[]byte)(ptr) = []byte(string(val))
				wasSet = true
			case string:
				*(*[]byte)(ptr) = []byte(val)
				wasSet = true
			}

			if !wasSet {
				switch val := convertToUniformType(src, srcV).(type) {
				case []byte:
					*(*[]byte)(ptr) = val
					wasSet = true
				case []rune:
					*(*[]byte)(ptr) = []byte(string(val))
					wasSet = true
				case string:
					*(*[]byte)(ptr) = []byte(val)
					wasSet = true
				}
			}
		}

		if kind == reflect.Int32 {
			switch val := src.(type) {
			case []byte:
				*(*[]rune)(ptr) = []rune(string(val))
				wasSet = true
			case []rune:
				*(*[]rune)(ptr) = val
				wasSet = true
			case string:
				*(*[]rune)(ptr) = []rune(val)
				wasSet = true
			}

			if !wasSet {
				switch val := convertToUniformType(src, srcV).(type) {
				case []byte:
					*(*[]rune)(ptr) = []rune(string(val))
					wasSet = true
				case []rune:
					*(*[]rune)(ptr) = val
					wasSet = true
				case string:
					*(*[]rune)(ptr) = []rune(val)
					wasSet = true
				}
			}
		}

	case reflect.String:
		switch val := convertToUniformType(src, srcV).(type) {
		case []byte:
			*(*string)(ptr) = string(val)
			wasSet = true

		case string:
			*(*string)(ptr) = val
			wasSet = true
		}

	case reflect.Bool:
		switch val := convertToUniformType(src, srcV).(type) {
		case bool:
			*(*bool)(ptr) = val
			wasSet = true

		case int64:
			*(*bool)(ptr) = val != 0
			wasSet = true

		case uint64:
			*(*bool)(ptr) = val != 0
			wasSet = true

		case string:
			if flags.Is(SF_STRCONV) {
				var v bool
				v, err = strconv.ParseBool(val)
				wasSet, err = setUnsafePtr(ptr, v, err)

			}
		}
	case reflect.Pointer:
		target := _dstElemVal
		if target.IsNil() {
			target = reflect.New(_dstElemVal.Type().Elem())
		}
		wasSet, err = rScan(target, srcV, src, flags&^fromScan)
		if wasSet && err == nil && _dstElemVal.IsNil() {
			_dstElemVal.Set(target)
		}
		return wasSet, err
	case reflect.Interface:
		if _dstElemVal.Type().NumMethod() == 0 {
			*(*any)(ptr) = src
			wasSet = true
		}
	}

	if err != nil {
		return false, err
	}

	if wasSet {
		return true, err
	}

	if dstElemTyp == nil {
		dstElemTyp = _dstElemVal.Type()
	}

	if flags.Is(SF_REFLECTCONV) && srcV.Type().ConvertibleTo(dstElemTyp) {
		srcV = srcV.Convert(dstElemTyp)
		_dstElemVal.Set(srcV)
		return true, err
	}

	if flags.Is(SF_NO_REG) {
		return false, err
	}

	srcT := srcV.Type()
	scanner, ok := _reg.Get(dstElemTyp, srcT)
	if !ok {
		return false, err
	}

	return scanner(_dstElemVal, dstElemTyp, srcV, flags)
}

// Tries to convert val to an expected type.
//
// For example, all ints will be converted to int64
// The same logic goes for uint, float and complex respectively.
func ConvertToUniformType(val any) any {
	return convertToUniformType(val, reflect.ValueOf(val))
}

func convertToUniformType(val any, valOfVal reflect.Value) any {
	var isNil bool
	switch v := val.(type) {
	case int64,
		uint64,
		float64,
		complex128,
		[]byte,
		[]rune,
		string,
		bool:
		return v

	case int:
		return int64(v)
	case int8:
		return int64(v)
	case int16:
		return int64(v)
	case int32:
		return int64(v)
	case uint:
		return uint64(v)
	case uint8:
		return uint64(v)
	case uint16:
		return uint64(v)
	case uint32:
		return uint64(v)
	case uintptr:
		return uint64(v)
	case float32:
		return float64(v)
	case complex64:
		return complex128(v)

	case time.Time,
		uuid.UUID:
		return v

	case timeObject:
		// see queries/src/drivers/types.go time types
		return v.Time()

	case reflect.Value:
		if !valOfVal.IsValid() {
			valOfVal = v
		}

	case nil:
		// fallthrough to valOfVal reflection check
		isNil = true
	}

	if (*value)(unsafe.Pointer(&valOfVal)).flag == 0 && !isNil {
		valOfVal = reflect.ValueOf(val)
	}

	switch (reflect.Kind)((*value)(unsafe.Pointer(&valOfVal)).flag & _flagKindMask) {
	case reflect.Int,
		reflect.Int8,
		reflect.Int16,
		reflect.Int32,
		reflect.Int64:
		return valOfVal.Int()

	case reflect.Uint,
		reflect.Uint8,
		reflect.Uint16,
		reflect.Uint32,
		reflect.Uint64,
		reflect.Uintptr:
		return valOfVal.Uint()

	case reflect.Float32,
		reflect.Float64:
		return valOfVal.Float()

	case reflect.String:
		eface := emptyInterface{
			typ:  stringIfaceType,
			word: (*ptrValue)(unsafe.Pointer(&valOfVal)).ptr,
		}
		return *(*any)(unsafe.Pointer(&eface))

	case reflect.Bool:
		eface := emptyInterface{
			typ:  boolIfaceType,
			word: (*ptrValue)(unsafe.Pointer(&valOfVal)).ptr,
		}
		return *(*any)(unsafe.Pointer(&eface))

	case reflect.Array:
		valTyp := valOfVal.Type()
		if valTyp.Elem().Kind() == reflect.Uint8 && valTyp.Len() == 16 {
			eface := emptyInterface{
				typ:  uuidIfaceType,
				word: (*ptrValue)(unsafe.Pointer(&valOfVal)).ptr,
			}
			return *(*any)(unsafe.Pointer(&eface))
		}

	case reflect.Slice:
		elem := valOfVal.Type().Elem()
		kind := elem.Kind()

		switch kind {
		case reflect.Uint8:
			return valOfVal.Bytes()
		case reflect.Int32:
			return danger.UnsafeRunes(valOfVal)
		}
	}

	return val
}

type ptrValue struct {
	typ  uintptr
	ptr  unsafe.Pointer
	flag uintptr
}

var (
	boolIfaceType   = typeOfIfacePtr[bool]()
	uuidIfaceType   = typeOfIfacePtr[uuid.UUID]()
	stringIfaceType = typeOfIfacePtr[string]()
)

func typeOfIfacePtr[T any]() uintptr {
	rv := reflect.ValueOf(new(T)).Elem()
	return (*value)(unsafe.Pointer(&rv)).typ
}

type emptyInterface struct {
	typ  uintptr
	word unsafe.Pointer
}
