package terminate

import "testing"

func TestRegistry_MarkThenMarked(t *testing.T) {
	r := NewRegistry()
	r.Mark("42")

	if !r.Marked("42", 0) {
		t.Error("Marked(42, 0) = false, want true after Mark(42)")
	}
	if r.Marked("7", 0) {
		t.Error("Marked(7, 0) = true, want false (never marked)")
	}
}

// A nil *Registry must stay inert: every method is safe to call and reports
// "not terminated". Only tests reach the nil receivers (see Registry).
func TestRegistry_NilIsInert(t *testing.T) {
	var r *Registry
	r.Mark("42") // must not panic
	if r.Marked("42", 0) {
		t.Error("Marked(42, 0) on a nil Registry = true, want false")
	}
}
