package daemon

import (
	"errors"
	"otto/internal/k8s"
	"reflect"
)

// KubernetesAdapters selects OS/environment implementations for isolated hosts.
// Nil retains source production defaults. State, HOME, policy, credentials and
// the one shared Usage engine remain mandatory composition-root dependencies.
type KubernetesAdapters struct {
	Environment []string
	Executor    k8s.Executor
	Locator     *k8s.ToolLocator
}

// cloneKubernetesAdapters preserves nil-versus-empty semantics while removing
// mutable slice/pointer aliases. The root invokes it before retaining adapters.
func cloneKubernetesAdapters(in *KubernetesAdapters) (*KubernetesAdapters, error) {
	if in == nil {
		return nil, nil
	}
	if in.Executor != nil {
		value := reflect.ValueOf(in.Executor)
		switch value.Kind() {
		case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
			if value.IsNil() {
				return nil, errors.New("Kubernetes executor is typed nil")
			}
		}
	}
	out := *in
	if in.Environment != nil {
		out.Environment = append([]string{}, in.Environment...)
	}
	if in.Locator != nil {
		locator := *in.Locator
		if locator.Path != nil {
			path := *locator.Path
			locator.Path = &path
		}
		if locator.Home != nil {
			home := *locator.Home
			locator.Home = &home
		}
		if locator.SystemBins != nil {
			locator.SystemBins = append([]string{}, locator.SystemBins...)
		}
		out.Locator = &locator
	}
	return &out, nil
}
