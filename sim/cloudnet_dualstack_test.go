package sim

import (
	"errors"
	"testing"
)

func TestDualStackEngineRefusal(t *testing.T) {
	for _, c := range []struct {
		version    string
		components []string
		refused    bool
	}{
		{"29.1.0", []string{"Engine", "containerd"}, false},
		{"30.0.0", []string{"Engine"}, false},
		{"28.0.4", []string{"Engine"}, true},
		{"28.5.2", []string{"Engine"}, true},
		{"5.4.0", []string{"Podman Engine"}, true},
		{"", nil, true},
	} {
		err := dualStackEngineRefusal(c.version, c.components)
		if got := err != nil; got != c.refused {
			t.Errorf("%s %v: refused %v, want %v (%v)", c.version, c.components, got, c.refused, err)
		}
		if err != nil && !errors.Is(err, ErrDualStackEngine) {
			t.Errorf("%s: %v does not wrap ErrDualStackEngine", c.version, err)
		}
	}
}
