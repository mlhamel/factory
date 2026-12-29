package queue

import (
	"github.com/mlhamel/factory/internal/queue/config"
)

// Provider-key shims (#1183): the key store moved to
// internal/queue/config; queue call sites keep the bare names.

type providerKeyResolution = config.ProviderKeyResolution

func resolveProviderKey(provider, model string) (providerKeyResolution, error) {
	return config.ResolveProviderKey(provider, model)
}

func pathMaybeHome(value, fallback string) string {
	return config.PathMaybeHome(value, fallback)
}

func ensureOpenCodeDirs(e *Env) error {
	return config.EnsureOpenCodeDirs(e)
}

func validateProviderKeyShape(provider, key string) error {
	return config.ValidateProviderKeyShape(provider, key)
}

func providerKeyPath(provider string) (string, error) {
	return config.ProviderKeyPath(provider)
}

func storeProviderKey(provider, key string) (string, error) {
	return config.StoreProviderKey(provider, key)
}

func providerKeysDir() (string, error) {
	return config.ProviderKeysDir()
}

var providerEnvKeys = config.ProviderEnvKeys

var providerNames = config.ProviderNames

var providerEgressHosts = config.ProviderEgressHosts

func providerEgressHost(provider string) string {
	return config.ProviderEgressHost(provider)
}
