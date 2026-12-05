package registryvocab_test

import (
	"fmt"
	"testing"

	"spindrift.dev/launcher/internal/registryvocab"
)

func TestParseBinding(t *testing.T) {
	for _, want := range []registryvocab.Binding{registryvocab.BindingConfig, registryvocab.BindingIntercept} {
		got, err := registryvocab.ParseBinding(string(want))
		if err != nil || got != want {
			t.Errorf("ParseBinding(%q) = %q, %v; want %q, nil", want, got, err, want)
		}
	}
	for _, s := range []string{"foo", ""} {
		_, err := registryvocab.ParseBinding(s)
		msg := fmt.Sprintf(`binding %q is not one of "config", "intercept"`, s)
		if err == nil || err.Error() != msg {
			t.Errorf("ParseBinding(%q) error = %v, want %q", s, err, msg)
		}
	}
}

func TestBindingOrDefault(t *testing.T) {
	for in, want := range map[registryvocab.Binding]registryvocab.Binding{
		"":                             registryvocab.BindingConfig,
		registryvocab.BindingConfig:    registryvocab.BindingConfig,
		registryvocab.BindingIntercept: registryvocab.BindingIntercept,
	} {
		if got := in.OrDefault(); got != want {
			t.Errorf("%q.OrDefault() = %q, want %q", in, got, want)
		}
	}
}

func TestBindingAvailable(t *testing.T) {
	for in, want := range map[registryvocab.Binding]bool{
		registryvocab.BindingConfig:    true,
		registryvocab.BindingIntercept: false,
	} {
		if got := in.Available(); got != want {
			t.Errorf("%q.Available() = %v, want %v", in, got, want)
		}
	}
}
