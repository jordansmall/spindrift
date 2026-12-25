package forge

// Unwrapper is implemented by an IssueTracker that wraps another one, in the
// manner of errors.Unwrap.
type Unwrapper interface {
	Unwrap() IssueTracker
}

// capabilityDecorator is implemented by a wrapper that replaces a capability As
// found below it. p is a *T for the capability type T asked for; decorate
// leaves a T it does not know untouched.
type capabilityDecorator interface {
	decorate(p any)
}

// As returns the outermost layer of it, following Unwrap, that implements T.
//
// An optional capability on an IssueTracker must be looked up with As, never a
// bare type assertion: embedding the IssueTracker interface hides every
// capability of the wrapped tracker, so a wrapper's own implementation
// shadows the wrapped tracker's and everything else shows through.
//
// A layer above the one that yields T may implement capabilityDecorator to
// wrap what As found. That lets it intercept a capability it cannot implement
// itself without claiming it for a wrapped tracker that lacks it.
func As[T any](it IssueTracker) (T, bool) {
	return resolveCapability[T](it, func(it IssueTracker) (IssueTracker, bool) {
		u, ok := it.(Unwrapper)
		if !ok {
			return nil, false
		}
		return u.Unwrap(), true
	})
}

// resolveCapability is the walk As and AsCodeForge share: unwrap steps one
// layer down, and a nil layer ends the walk.
func resolveCapability[T, L any](layer L, unwrap func(L) (L, bool)) (T, bool) {
	var decorators []capabilityDecorator
	for any(layer) != nil {
		if v, ok := any(layer).(T); ok {
			// Innermost first, so each layer wraps the ones below it.
			for i := len(decorators) - 1; i >= 0; i-- {
				decorators[i].decorate(&v)
			}
			return v, true
		}
		if d, ok := any(layer).(capabilityDecorator); ok {
			decorators = append(decorators, d)
		}
		next, ok := unwrap(layer)
		if !ok {
			break
		}
		layer = next
	}
	var zero T
	return zero, false
}

// CodeForgeUnwrapper is implemented by a CodeForge that wraps another one, in
// the manner of errors.Unwrap.
type CodeForgeUnwrapper interface {
	UnwrapCodeForge() CodeForge
}

// AsCodeForge returns the outermost layer of cf, following UnwrapCodeForge,
// that implements T, with As's decorator hook. Look up a CodeForge capability
// with it, never a bare type assertion, for the reason As gives.
func AsCodeForge[T any](cf CodeForge) (T, bool) {
	return resolveCapability[T](cf, func(cf CodeForge) (CodeForge, bool) {
		u, ok := cf.(CodeForgeUnwrapper)
		if !ok {
			return nil, false
		}
		return u.UnwrapCodeForge(), true
	})
}
