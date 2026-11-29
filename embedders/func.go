package embedders

import (
	"reflect"
	"slices"
)

// Func binds obj and returns a function with the registry signature.
// The function runs the current hooks and returns data from the last one invoked.
// It reports errors like [MethodRegistry.Call].
// If F has no final error result, the function panics on an invocation error.
// Binding creates one reflective wrapper.
// Cache misses reuse typed zero results.
func (r *MethodRegistry[F]) Func(obj any) F {
	// Resolve the plan on invocation so this function can be created before the caller registers its model.
	return r.makeFunc(obj, nil, -1)
}

// Collect returns one bound function per registered hook in declaration order.
// Each function resolves and invokes just its hook and returns the hook's data and error.
// If F has no final error result, it panics on an invocation error.
// Collect leaves the object untouched.
// A cache miss returns nil.
// A hit builds a slice and one wrapper per hook.
func (r *MethodRegistry[F]) Collect(obj any) []F {
	// Capture only the cached paths.
	// Building the functions leaves nil fields untouched until the caller selects and invokes a hook.
	p := r.planFor(obj)
	if p == nil {
		return nil
	}

	// Use the plan's order so each result corresponds to one known hook.
	funcs := make([]F, len(p.hooks))
	for i := range funcs {
		funcs[i] = r.makeFunc(obj, p, i)
	}
	return funcs
}

func (r *MethodRegistry[F]) makeFunc(obj any, collected *plan, index int) F {
	// Each closure retains obj for its lifetime and resolves live fields when invoked, so it can follow replacements made after collection.
	return reflect.MakeFunc(r.signature, func(args []reflect.Value) []reflect.Value {
		// A collected function already has its plan.
		// An aggregate function looks up the current plan to see later registrations.
		p := collected
		if p == nil {
			p = r.planFor(obj)
		}
		if p == nil {
			return r.zeroResults
		}

		// Narrow the plan so only the selected hook runs and context wrapping follows that hook's signature.
		hooks, usesContext := p.hooks, p.usesContext
		if collected != nil {
			hooks = hooks[index : index+1]
			usesContext = hooks[0].usesContext
		}

		// Prepare the same caller values as Call so context injection, nil handling, and validation share a single invocation path.
		var small [8]any
		input := small[:0]
		if len(args) > cap(input) {
			input = make([]any, 0, len(args))
		}
		for _, arg := range args {
			input = append(input, arg.Interface())
		}

		// Return the typed results of F and add error paths only for the aggregate function, which can fail in any of its hooks.
		data, err := r.invoke(hooks, usesContext, obj, input, collected == nil)
		return r.formatResults(data, err)
	}).Interface().(F)
}

func (r *MethodRegistry[F]) formatResults(data []reflect.Value, err error) []reflect.Value {
	// If F lacks an error result, panic so the hook failure is still visible.
	if err != nil && !r.hasStatus {
		panic(err)
	}

	// Return cached zero values when no data was produced.
	// Clone them only when an error needs to replace the final result.
	if len(data) == 0 {
		if err == nil {
			return r.zeroResults
		}
		results := slices.Clone(r.zeroResults)
		results[len(results)-1] = reflect.ValueOf(err)
		return results
	}

	// Preserve the hook's data and append status only when F declares it.
	if !r.hasStatus {
		return data
	}
	status := r.zeroResults[len(r.zeroResults)-1]
	if err != nil {
		status = reflect.ValueOf(err)
	}
	return append(data, status)
}
