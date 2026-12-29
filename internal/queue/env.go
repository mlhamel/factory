package queue

import (
	"github.com/mlhamel/factory/internal/queue/config"
)

// Env-construction shims (#1183): the constructors and label helpers
// moved to internal/queue/config; queue call sites keep the bare
// names.

func newEnv(repo, repoDir string) *Env {
	return config.NewEnv(repo, repoDir)
}

var defaultLabels = config.DefaultLabels

func labelsFromEnv() Labels {
	return config.LabelsFromEnv()
}

func envOff(raw string) bool {
	return config.EnvOff(raw)
}

func botUserMatches(login, botUser string) bool {
	return config.BotUserMatches(login, botUser)
}

func legacyStateRoot() string {
	return config.LegacyStateRoot()
}

func applyRepoConfigKnobs(root, provider, model string) (bool, error) {
	return config.ApplyRepoConfigKnobs(root, provider, model)
}

const defaultBotUser = config.DefaultBotUser

const factoryTomlName = config.FactoryTomlName

func slicesContains(list []string, want string) bool {
	return config.SlicesContains(list, want)
}

func seedRepoConfig(root string) (string, error) {
	return config.SeedRepoConfig(root)
}

func seedRepoConfigCheck(root string) (string, error) {
	return config.SeedRepoConfigCheck(root)
}

const repoConfigScaffold = config.RepoConfigScaffold
