package clone

import (
	"context"
	"reflect"
	"runtime"
	"sync"
	"testing"
)

type unexportedStruct struct {
	a int
	b string
	c *inner
}

func TestEdge_UnexportedFields(t *testing.T) {
	src := unexportedStruct{
		a: 42,
		b: "hello",
		c: &inner{Value: 99, Label: "secret"},
	}
	var dst unexportedStruct
	mustCopy(t, &dst, src)

	if dst.a != 42 || dst.b != "hello" || dst.c == nil || dst.c.Value != 99 {
		t.Fatalf("Unexported fields not cloned properly: %+v", dst)
	}
	assertNotSamePtr(t, "unexported pointer", dst.c, src.c)
}

type emptyStruct struct{}

func TestEdge_EmptyStruct(t *testing.T) {
	src := emptyStruct{}
	var dst emptyStruct
	mustCopy(t, &dst, src)
}

func TestEdge_MultiDimensionalArray(t *testing.T) {
	src := [2][2]int{{1, 2}, {3, 4}}
	var dst [2][2]int
	mustCopy(t, &dst, src)

	if dst[0][0] != 1 || dst[1][1] != 4 {
		t.Fatalf("Multi-dimensional array mismatch: %+v", dst)
	}
}

type ifaceCycle struct {
	Val any
}

func TestEdge_InterfaceCycle(t *testing.T) {
	src := &ifaceCycle{}
	src.Val = src // cycle through interface

	var dst *ifaceCycle
	mustCopy(t, &dst, src)

	if dst == nil {
		t.Fatalf("dst is nil")
	}
	if dst.Val != dst {
		t.Fatalf("Interface cycle not preserved. dst.Val points to %p, expected %p", dst.Val, dst)
	}
	assertNotSamePtr(t, "cycle root", dst, src)
}

type zeroIfaceStruct struct {
	I any
}

func TestEdge_NilInterface(t *testing.T) {
	src := zeroIfaceStruct{I: nil}
	var dst zeroIfaceStruct
	mustCopy(t, &dst, src)

	if dst.I != nil {
		t.Fatalf("Expected nil interface, got %v", dst.I)
	}
}

func TestEdge_NilPointerInInterface(t *testing.T) {
	var p *inner = nil
	src := zeroIfaceStruct{I: p}
	var dst zeroIfaceStruct
	mustCopy(t, &dst, src)

	if dst.I != p { // should match the typed nil pointer
		t.Fatalf("Expected typed nil pointer, got %v", dst.I)
	}
}

type pointerArgTest struct {
	id   int
	name string
}

func TestEdge_WeirdPointerArgumentsSrc(t *testing.T) {
	var (
		dst     *pointerArgTest
		____src = &pointerArgTest{
			id:   5,
			name: "WeirdPointerArgumentsSrc",
		}
		___src = &____src
		__src  = &___src
		_src   = &__src
		src    = &_src
	)

	mustCopy(t, &dst, &src)

	if dst.name != "WeirdPointerArgumentsSrc" {
		t.Fatalf("Expected id to be %d, got %d", 5, dst.id)
	}

	if dst.name != "WeirdPointerArgumentsSrc" {
		t.Fatalf("Expected name to be %q, got %q", "WeirdPointerArgumentsSrc", dst.name)
	}
}

func TestEdge_WeirdPointerArgumentsDst(t *testing.T) {
	var (
		____dst *pointerArgTest
		___dst  = &____dst
		__dst   = &___dst
		_dst    = &__dst
		dst     = &_dst
		src     = &pointerArgTest{
			id:   5,
			name: "WeirdPointerArgumentsDst",
		}
	)

	mustCopy(t, &dst, &src)

	if ____dst.name != "WeirdPointerArgumentsDst" {
		t.Fatalf("Expected id to be %d, got %d", 5, ____dst.id)
	}

	if ____dst.name != "WeirdPointerArgumentsDst" {
		t.Fatalf("Expected name to be %q, got %q", "WeirdPointerArgumentsDst", ____dst.name)
	}
}

//go:noinline
func growStack(depth int) int {
	var buf [256]int
	if depth <= 0 {
		return buf[0]
	}
	buf[depth%256] = growStack(depth - 1)
	return buf[depth%256]
}

type stackEscapeRel struct {
	parent any
	ctx    context.Context
	items  []int
}

func (r *stackEscapeRel) CCopy(ctx context.Context, s *State, dst *stackEscapeRel, caller Caller) error {
	if sc, ok := caller.(StructCaller); ok {
		dst.parent = sc.Val.Addr().Interface()
	}
	dst.ctx = ctx
	return s.Copy(ctx, &dst.items, r.items, caller)
}

type stackEscapeModel struct {
	ID    int
	Title string
	Rel   *stackEscapeRel
}

type stackEscapeParentOnlyRel struct {
	parent any
	items  []int
}

func (r *stackEscapeParentOnlyRel) CCopy(ctx context.Context, s *State, dst *stackEscapeParentOnlyRel, caller Caller) error {
	if sc, ok := caller.(StructCaller); ok {
		dst.parent = sc.Val.Addr().Interface()
	}
	return s.Copy(ctx, &dst.items, r.items, caller)
}

type stackEscapeParentOnlyModel struct {
	ID    int
	Title string
	Rel   *stackEscapeParentOnlyRel
}

//go:noinline
func runCloneAtDepth(depth int, ctx context.Context, src stackEscapeParentOnlyModel, out *[]stackEscapeParentOnlyModel) int {
	var pad [256]int
	if depth > 0 {
		pad[0] = runCloneAtDepth(depth-1, ctx, src, out)
		return pad[0]
	}
	for range 50 {
		cloned, _ := Clone[stackEscapeParentOnlyModel](ctx, src, Flag(CF_NOVALIDATE))
		*out = append(*out, cloned)
	}
	return int(pad[1])
}

func TestEdge_StackEscapeCrash(t *testing.T) {
	src := stackEscapeModel{
		ID:    1,
		Title: "TEST",
		Rel: &stackEscapeRel{
			items: []int{10, 20, 30},
		},
	}

	var kept []stackEscapeModel
	var keptPtrs []*stackEscapeModel

	for range 200 {
		cloned, err := Clone[stackEscapeModel](t.Context(), src, Flag(CF_NOVALIDATE))
		if err != nil {
			t.Fatalf("Clone failed: %v", err)
		}
		kept = append(kept, cloned)

		var copied *stackEscapeModel
		if err := Copy(t.Context(), &copied, &src, Flag(CF_NOVALIDATE)); err != nil {
			t.Fatalf("Copy failed: %v", err)
		}
		keptPtrs = append(keptPtrs, copied)
	}

	growStack(2000)

	var sink [][]byte
	for range 10 {
		for range 500 {
			sink = append(sink, make([]byte, 9472))
		}
		runtime.GC()
	}
	runtime.KeepAlive(sink)
	runtime.KeepAlive(kept)
	runtime.KeepAlive(keptPtrs)
}

func TestEdge_StackEscapeCrash_Clone(t *testing.T) {
	src := stackEscapeParentOnlyModel{
		ID:    1,
		Title: "TEST",
		Rel: &stackEscapeParentOnlyRel{
			items: []int{10, 20, 30},
		},
	}

	var kept []stackEscapeParentOnlyModel
	// At depth 10 (~20KB frame usage), the goroutine stack is in a 32KB stackLarge span.
	runCloneAtDepth(10, t.Context(), src, &kept)

	// Grow stack past 32KB so the 32KB stackLarge span is freed by copystack.
	growStack(2000)

	var sink [][]byte
	for range 10 {
		for range 500 {
			sink = append(sink, make([]byte, 9472))
		}
		runtime.GC()
	}
	runtime.KeepAlive(sink)
	runtime.KeepAlive(kept)
}

//go:noinline
func runCopyAtDepth(depth int, ctx context.Context, src *stackEscapeModel, out *[]*stackEscapeModel) int {
	var pad [256]int
	if depth > 0 {
		pad[0] = runCopyAtDepth(depth-1, ctx, src, out)
		return pad[0]
	}
	for range 50 {
		var copied *stackEscapeModel
		if err := Copy(ctx, &copied, src, Flag(CF_NOVALIDATE)); err != nil {
			panic(err)
		}
		*out = append(*out, copied)
	}
	return int(pad[1])
}

func TestEdge_StackEscapeCrash_CopyCtx(t *testing.T) {
	src := stackEscapeModel{
		ID:    1,
		Title: "TEST",
		Rel: &stackEscapeRel{
			items: []int{10, 20, 30},
		},
	}

	var keptPtrs []*stackEscapeModel
	runCopyAtDepth(10, t.Context(), &src, &keptPtrs)

	growStack(2000)

	var sink [][]byte
	for range 10 {
		for range 500 {
			sink = append(sink, make([]byte, 9472))
		}
		runtime.GC()
	}
	runtime.KeepAlive(sink)
	runtime.KeepAlive(keptPtrs)
}

func TestEdge_StackEscapeCrash_Copy(t *testing.T) {
	src := stackEscapeModel{
		ID:    1,
		Title: "TEST",
		Rel: &stackEscapeRel{
			items: []int{10, 20, 30},
		},
	}

	var keptPtrs []*stackEscapeModel
	for range 200 {
		var copied *stackEscapeModel
		if err := Copy(t.Context(), &copied, &src, Flag(CF_NOVALIDATE)); err != nil {
			t.Fatalf("Copy failed: %v", err)
		}
		keptPtrs = append(keptPtrs, copied)
	}

	growStack(2000)

	var sink [][]byte
	for range 10 {
		for range 500 {
			sink = append(sink, make([]byte, 9472))
		}
		runtime.GC()
	}
	runtime.KeepAlive(sink)
	runtime.KeepAlive(keptPtrs)
}

func TestEdge_SharedMapReferenceGC(t *testing.T) {
	sharedMap := map[string]int{"a": 1, "b": 2, "c": 3}
	type mapSharingStruct struct {
		M1 map[string]int
		M2 map[string]int
	}
	src := mapSharingStruct{
		M1: sharedMap,
		M2: sharedMap,
	}

	var dst mapSharingStruct
	mustCopy(t, &dst, src)

	runtime.GC()

	if dst.M1["a"] != 1 || dst.M2["b"] != 2 || dst.M2["c"] != 3 {
		t.Fatalf("shared map values corrupted: M1=%v, M2=%v", dst.M1, dst.M2)
	}
	dst.M1["a"] = 999
	if dst.M2["a"] != 999 {
		t.Fatalf("expected M1 and M2 to share map instance, got M2['a']=%d", dst.M2["a"])
	}
	if sharedMap["a"] == 999 {
		t.Fatal("original map was mutated")
	}
}

type firstFieldCollisionStruct struct {
	FirstField int
	Pad1       *int
	Pad2       *string
	FirstPtr   *int
	SelfPtr    *firstFieldCollisionStruct
}

func TestEdge_StructAndFirstFieldSameAddress(t *testing.T) {
	s := &firstFieldCollisionStruct{
		FirstField: 42,
	}
	s.FirstPtr = &s.FirstField
	s.SelfPtr = s

	type holder struct {
		FirstPtr  *int
		StructPtr *firstFieldCollisionStruct
	}
	src := holder{
		FirstPtr:  &s.FirstField,
		StructPtr: s,
	}

	var dst holder
	mustCopy(t, &dst, src)

	runtime.GC()

	if dst.StructPtr == nil || dst.StructPtr.SelfPtr != dst.StructPtr {
		t.Fatalf("expected dst.StructPtr.SelfPtr == dst.StructPtr, got %p vs %p", dst.StructPtr.SelfPtr, dst.StructPtr)
	}
	if dst.FirstPtr == nil || *dst.FirstPtr != 42 {
		t.Fatalf("expected *dst.FirstPtr == 42, got %v", dst.FirstPtr)
	}
}

func TestEdge_SharedSliceDifferentLengthsAndEmptySlice(t *testing.T) {
	backing := []int{10, 20, 30, 40, 50}
	src := struct {
		Short []int
		Long  []int
		Empty []int
		Nil   []int
	}{
		Short: backing[:1],
		Long:  backing[:5],
		Empty: []int{},
		Nil:   nil,
	}

	var dst struct {
		Short []int
		Long  []int
		Empty []int
		Nil   []int
	}
	mustCopy(t, &dst, src)

	runtime.GC()

	if len(dst.Short) != 1 || cap(dst.Short) < 5 {
		t.Fatalf("unexpected Short len=%d cap=%d", len(dst.Short), cap(dst.Short))
	}
	if len(dst.Long) != 5 || cap(dst.Long) < 5 {
		t.Fatalf("unexpected Long len=%d cap=%d", len(dst.Long), cap(dst.Long))
	}
	if dst.Empty == nil || len(dst.Empty) != 0 {
		t.Fatalf("expected non-nil empty slice for Empty, got nil=%v len=%d", dst.Empty == nil, len(dst.Empty))
	}
	if dst.Nil != nil {
		t.Fatalf("expected nil slice for Nil, got %v", dst.Nil)
	}
}

func TestEdge_NilPointerWithCCopyMethod(t *testing.T) {
	src := stackEscapeModel{
		ID:    2,
		Title: "NIL_REL",
		Rel:   nil,
	}
	var dst stackEscapeModel
	if err := Copy(t.Context(), &dst, src); err != nil {
		t.Fatalf("Copy with nil CCopy field failed: %v", err)
	}
	if dst.Rel != nil {
		t.Fatalf("expected dst.Rel to remain nil, got %+v", dst.Rel)
	}
}

func TestEdge_StructToMapWithSliceAndMapFields(t *testing.T) {
	type complexStruct struct {
		ID    int
		Tags  []string
		Props map[string]int
	}
	src := complexStruct{
		ID:    7,
		Tags:  []string{"a", "b", "c", "d"},
		Props: map[string]int{"x": 10, "y": 20},
	}
	var dst map[string]any
	if err := Copy(t.Context(), &dst, src); err != nil {
		t.Fatalf("StructToMap Copy failed: %v", err)
	}

	runtime.GC()

	tags, ok := dst["Tags"].([]string)
	if !ok || len(tags) != 4 || tags[0] != "a" || tags[3] != "d" {
		t.Fatalf("unexpected Tags in map: ok=%v", ok)
	}
	props, ok := dst["Props"].(map[string]int)
	if !ok || props["x"] != 10 || props["y"] != 20 {
		t.Fatalf("unexpected Props in map: ok=%v", ok)
	}
}

func TestEdge_AllowListStructSecondFieldMutex(t *testing.T) {
	// Ensure int is cached in OK.knownTypes as _true.
	_ = OK.Type(t.Context(), reflect.TypeFor[int]())

	type structWithSecondFieldMutex struct {
		AllowedFirstField int
		DisallowedSecond  sync.Mutex
	}
	var val any = structWithSecondFieldMutex{
		AllowedFirstField: 1,
	}
	if OK.Value(t.Context(), reflect.ValueOf(&val).Elem()) {
		t.Fatal("expected OK.Value on struct with sync.Mutex in second field to be disallowed")
	}
}
