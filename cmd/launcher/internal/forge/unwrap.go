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
	var decorators []capabilityDecorator
	for it != nil {
		if v, ok := it.(T); ok {
			// Innermost first, so each layer wraps the ones below it.
			for i := len(decorators) - 1; i >= 0; i-- {
				decorators[i].decorate(&v)
			}
			return v, true
		}
		if d, ok := it.(capabilityDecorator); ok {
			decorators = append(decorators, d)
		}
		u, ok := it.(Unwrapper)
		if !ok {
			break
		}
		it = u.Unwrap()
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
// that implements T. Look up a CodeForge capability with it, never a bare type
// assertion, for the reason As gives.
func AsCodeForge[T any](cf CodeForge) (T, bool) {
	for cf != nil {
		if v, ok := cf.(T); ok {
			return v, true
		}
		u, ok := cf.(CodeForgeUnwrapper)
		if !ok {
			break
		}
		cf = u.UnwrapCodeForge()
	}
	var zero T
	return zero, false
}
