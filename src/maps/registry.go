package maps

import (
	"fmt"
	"sort"
	"strings"
)

// Options is what an adapter factory receives: the provider's API key from
// MAPS_<PROVIDER>_API_KEY (empty when none is set) and the shared HTTP
// client with its timeout and error mapping.
type Options struct {
	APIKey string
	Client *HTTPClient
}

// Factory builds one provider's adapter. A factory for a real company must
// refuse an empty key with ErrNotConfigured.
type Factory func(Options) (Provider, error)

// Registry lists the adapters built into this server.
type Registry struct {
	factories map[string]Factory
}

// DefaultRegistry holds every adapter of this build. Only the dummy exists
// until a real maps company is chosen; its adapter is registered here.
func DefaultRegistry() *Registry {
	registry := NewRegistry()
	registry.Register(DummyProviderName, newDummyProvider)
	return registry
}

// NewRegistry returns an empty registry (tests add fakes to it).
func NewRegistry() *Registry {
	return &Registry{factories: map[string]Factory{}}
}

// Register adds an adapter. It panics on a bad or duplicate name, which is a
// programming error caught by the first test run.
func (registry *Registry) Register(name string, factory Factory) {
	if !validProviderName(name) || factory == nil {
		panic(fmt.Sprintf("maps: invalid provider registration %q", name))
	}
	if _, exists := registry.factories[name]; exists {
		panic(fmt.Sprintf("maps: provider %q registered twice", name))
	}
	registry.factories[name] = factory
}

// Names returns the registered provider names, sorted.
func (registry *Registry) Names() []string {
	names := make([]string, 0, len(registry.factories))
	for name := range registry.factories {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// New builds the named provider with its key slot. The adapter's Name must
// equal the registered name.
func (registry *Registry) New(name string, keys map[string]string, client *HTTPClient) (Provider, error) {
	factory, ok := registry.factories[name]
	if !ok {
		return nil, fmt.Errorf("%w: provider %q is not built into this server", ErrNotConfigured, name)
	}
	provider, err := factory(Options{APIKey: keys[name], Client: client})
	if err != nil {
		return nil, err
	}
	if provider == nil || provider.Name() != name || provider.MaxOrigins() < 1 {
		return nil, fmt.Errorf("%w: provider %q adapter is inconsistent", ErrNotConfigured, name)
	}
	return provider, nil
}

// validProviderName matches the maps_provider_setting CHECK.
func validProviderName(name string) bool {
	if len(name) < 2 || len(name) > 40 || name[0] < 'a' || name[0] > 'z' {
		return false
	}
	return strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789_") == ""
}
