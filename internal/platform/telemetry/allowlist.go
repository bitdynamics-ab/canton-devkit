package telemetry

import "strings"

var allowedCounters = map[string]map[string]struct{}{
	"dpm/command":                set(commandVerbs...),
	"dpm/command_exit":           nil,
	"dpm/channel":                set("stable", "nightly", "dev"),
	"dpm/os":                     set("linux", "darwin", "windows"),
	"dpm/arch":                   set("amd64", "arm64"),
	"dpm/ci":                     set("true", "false"),
	"dpm/llm_agent":              set("claude", "copilot", "cursor", "gemini", "none"),
	"dpm/docker_engine":          set("docker", "colima", "orbstack", "podman", "other"),
	"dpm/compose_version_bucket": set("v2.20-", "v2.20-v2.27", "v2.28+"),
	"dpm/doctor_fail":            nil,
	"dpm/token_action":           set(tokenActions...),
	"dpm/ui_feature":             set(uiFeatures...),
	"dpm/install":                set("linux", "darwin", "windows"),
	"dpm/install_surface":        set("apt"),
	"dpm/invoker":                set("cli", "dpm", "ui", "github_action"),
	"dpm/ci_provider":            set("github_actions", "gitlab", "other", "none"),
	"dpm/profile":                set("default", "multi-sync", "yaml", "pqs"),
	"dpm/network_kind":           set("devnet", "testnet", "mainnet", "other"),
	"dpm/check_fail":             nil,
}

var commandVerbs = []string{
	"up", "down", "restart", "status", "list", "doctor", "logs", "env",
	"creds", "remove", "clean", "snapshot", "restore", "versions", "ui", "container",
	"refresh", "metrics", "contracts", "tx", "dar", "skills", "telemetry",
	"pause", "resume", "token", "check", "diagnose", "participants", "network",
	"topology",
}

var tokenActions = []string{
	"create", "mint", "transfer", "burn", "balance",
	"balances", "summary", "activity", "party", "faucet",
}

var uiFeatures = []string{
	"instances", "dar", "explorer", "metrics", "tokens", "skills", "backup",
	"participants", "health", "diagnostics", "networks", "pqs", "topology",
}

func set(items ...string) map[string]struct{} {
	m := make(map[string]struct{}, len(items))
	for _, it := range items {
		m[it] = struct{}{}
	}
	return m
}

func allowed(chart, bucket string) bool {
	buckets, ok := allowedCounters[chart]
	if !ok {
		return false
	}
	if buckets == nil {
		switch chart {
		case "dpm/command_exit":
			return validCommandExit(bucket)
		case "dpm/doctor_fail", "dpm/check_fail":
			return bucket != ""
		}
		return false
	}
	_, ok = buckets[bucket]
	return ok
}

func validCommandExit(bucket string) bool {
	i := strings.LastIndexByte(bucket, '/')
	if i < 0 {
		return false
	}
	verb, outcome := bucket[:i], bucket[i+1:]
	if outcome != "ok" && outcome != "fail" {
		return false
	}
	_, ok := allowedCounters["dpm/command"][verb]
	return ok
}
