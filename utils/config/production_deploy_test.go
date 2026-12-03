package config

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
	"nighttroop.t1d.nz/utils/consts"
)

const (
	productionFlyTomls = "../../docs/deploy/prod_flyio/*.fly.toml"
	productionWorkflow = "../../.github/workflows/deploy-production.yml"
	stagingWorkflow    = "../../.github/workflows/deploy-staging.yml"
	dockerfile         = "../../Dockerfile"
)

// readFlyToml is the settings of a fly.toml as "section.key" to its value, without quotes or comments, which is all
// of TOML these files use
func readFlyToml(t *testing.T, path string) map[string]string {
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	settings, section := map[string]string{}, ""
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			section = strings.Trim(line, "[]") + "."
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		require.True(t, ok, "not a setting: %s", line)
		settings[section+strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), `"`)
	}
	return settings
}

// withoutComments is the lines of a file that are not comments, as a comment may name what the file must not do
func withoutComments(t *testing.T, path string) string {
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	kept := []string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

// Production on Fly.io is one server for each datacenter, each an environment with its own file
func TestProductionFlyTomls(t *testing.T) {
	paths, err := filepath.Glob(productionFlyTomls)
	require.NoError(t, err)
	require.Contains(t, paths, filepath.FromSlash("../../docs/deploy/prod_flyio/syd01.fly.toml"))
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) { checkProductionFlyToml(t, path) })
	}
	// Sydney has room for 1000 sites
	require.Equal(t, "1000", readFlyToml(t, paths[slices.Index(paths, filepath.FromSlash("../../docs/deploy/prod_flyio/syd01.fly.toml"))])["env.MAX_SITES"])
}

// checkProductionFlyToml is that an environment's file runs as production, on one machine that is never stopped for
// being idle, with every database on its volume, and has the time to back up before it is killed. Its app, host name
// and region are its environment's: the file <region><number>.fly.toml is the app nighttroop-<environment> at
// <environment>.nighttroop.nz, so no two environments are one app or one host.
func checkProductionFlyToml(t *testing.T, productionFlyToml string) {
	fly := readFlyToml(t, productionFlyToml)
	cfg, err := readServerConfig(consts.Production, map[string]string{})
	require.NoError(t, err)

	environment := strings.TrimSuffix(filepath.Base(productionFlyToml), ".fly.toml")
	require.Regexp(t, `^[a-z]+[0-9]+$`, environment)
	require.Equal(t, "nighttroop-"+environment, fly["app"])
	require.Equal(t, environment+".nighttroop.nz", fly["env.HOST_NAME"])
	require.Equal(t, strings.TrimRight(environment, "0123456789"), fly["primary_region"])
	delete(fly, "app")

	require.Equal(t, "production", fly["env.MODE"])
	require.Equal(t, "https", fly["env.HOST_PROTOCOL"])
	// The server writes only under DATA_DIR, which must be the volume, or a deploy starts from an empty disk
	require.Equal(t, "/data", fly["env.DATA_DIR"])
	require.Equal(t, fly["env.DATA_DIR"], fly["mounts.destination"])
	require.NotEmpty(t, fly["mounts.source"])
	require.NotEqual(t, "false", fly["mounts.scheduled_snapshots"])

	// Stopped, nothing syncs, alarms or backs up
	require.Equal(t, "off", fly["http_service.auto_stop_machines"])
	require.Equal(t, "1", fly["http_service.min_machines_running"])
	require.Equal(t, "always", fly["restart.policy"])
	// canary and bluegreen start a second machine, with its own empty volume; immediate does not wait for the check
	require.Equal(t, "rolling", fly["deploy.strategy"])

	require.Equal(t, strconv.Itoa(cfg.HostPort), fly["http_service.internal_port"])
	require.Equal(t, "/health", fly["http_service.checks.path"])
	// The server answers only its own host name, so a check with another is always refused
	require.Equal(t, fly["env.HOST_NAME"], fly["http_service.checks.headers.Host"])

	// The server stops on SIGTERM, and backs up before it exits (docs/deploy.md, step 3), so it gets 2 minutes or more
	require.Equal(t, "SIGTERM", fly["kill_signal"])
	killTimeout, err := strconv.Atoi(fly["kill_timeout"])
	require.NoError(t, err)
	require.GreaterOrEqual(t, killTimeout, 120)
	require.LessOrEqual(t, killTimeout, 300, "the most Fly allows")

	// Nothing of staging, and no secret in a committed file
	for key := range fly {
		for _, never := range []string{"STAGING", "CAPTURE_REQUESTS", "KEY_SETS", "SECRET", "ACCESS_KEY", "TOKEN", "DSN",
			"ROUTING_KEY", "API_KEY", "DELETE_AFTER_INACTIVITY_MINS"} {
			require.NotContains(t, key, never)
		}
	}
	require.NotContains(t, withoutComments(t, productionFlyToml), "staging")

	// What it sets is a config production starts with, once the secrets are there
	delete(fly, "env.MODE")
	env := map[string]string{}
	for key, value := range fly {
		if name, ok := strings.CutPrefix(key, "env."); ok {
			env[name] = value
		}
	}
	cfg, err = readServerConfig(consts.Production, env)
	require.NoError(t, err)
	require.Empty(t, env, "settings the server does not know")
	require.Equal(t, "/data/db", cfg.DBDir())
}

// The image production runs on Fly.io gives the volume to the server's user and runs the server: it cannot delete
// the databases, as staging's does when one cannot be migrated
func TestProductionImageKeepsDatabases(t *testing.T) {
	stages := regexp.MustCompile(`(?m)^FROM `).Split(withoutComments(t, dockerfile), -1)
	var flyio string
	for _, stage := range stages {
		if strings.HasPrefix(stage, "server AS flyio\n") {
			flyio = stage
		}
	}
	require.NotEmpty(t, flyio, "the Dockerfile has no flyio target")
	require.Equal(t, "server", strings.TrimSpace(stages[len(stages)-1]), "the default image is the server")

	require.Contains(t, flyio, "rm /usr/local/bin/try_migrate_or_delete")
	require.Contains(t, flyio, `exec su-exec nighttroop nighttroop \"$@\"`)
	for _, never := range []string{"staging", "rm -r", "COPY"} {
		require.NotContains(t, flyio, never)
	}
	require.Equal(t, 1, strings.Count(flyio, "try_migrate_or_delete"))
}

// The production workflow deploys only a version tag whose commit is on main and passed CI, one at a time, with the
// production config, target and token
func TestProductionWorkflowDeploysOnlyCheckedTags(t *testing.T) {
	raw, err := os.ReadFile(productionWorkflow)
	require.NoError(t, err)
	var workflow struct {
		On struct {
			Push struct {
				Tags     []string `yaml:"tags"`
				Branches []string `yaml:"branches"`
			} `yaml:"push"`
			Dispatch struct {
				Inputs map[string]struct {
					Required bool `yaml:"required"`
				} `yaml:"inputs"`
			} `yaml:"workflow_dispatch"`
		} `yaml:"on"`
		Jobs map[string]struct {
			If          string `yaml:"if"`
			Environment string `yaml:"environment"`
			Strategy    struct {
				MaxParallel int               `yaml:"max-parallel"`
				FailFast    bool              `yaml:"fail-fast"`
				Matrix      map[string]string `yaml:"matrix"`
			} `yaml:"strategy"`
			Concurrency struct {
				Group  string `yaml:"group"`
				Cancel bool   `yaml:"cancel-in-progress"`
			} `yaml:"concurrency"`
			Steps []struct {
				If              string `yaml:"if"`
				Run             string `yaml:"run"`
				ContinueOnError bool   `yaml:"continue-on-error"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &workflow))

	require.Equal(t, []string{"v*"}, workflow.On.Push.Tags)
	require.Empty(t, workflow.On.Push.Branches, "a push to a branch never deploys production")
	require.True(t, workflow.On.Dispatch.Inputs["tag"].Required)
	require.Len(t, workflow.Jobs, 1)
	job := workflow.Jobs["deploy"]
	require.Contains(t, job.If, "vars.PRODUCTION_FLYIO_ENVIRONMENTS != ''")
	// Each environment in turn, stopping at the first that fails, and one deploy of an environment at a time
	require.Equal(t, 1, job.Strategy.MaxParallel)
	require.True(t, job.Strategy.FailFast)
	require.Equal(t, "${{ fromJSON(vars.PRODUCTION_FLYIO_ENVIRONMENTS) }}", job.Strategy.Matrix["environment"])
	require.Equal(t, "production-${{ matrix.environment }}", job.Environment)
	require.Equal(t, "deploy-production-${{ matrix.environment }}", job.Concurrency.Group)
	require.False(t, job.Concurrency.Cancel)

	// Each check is a step before the deploy that fails the job, and the release is checked after it
	stepWith := func(text string) int {
		found := -1
		for i, step := range job.Steps {
			require.False(t, step.ContinueOnError)
			if strings.Contains(step.Run, text) {
				require.Equal(t, -1, found, "two steps have %s", text)
				require.Empty(t, step.If, "the step with %s always runs", text)
				found = i
			}
		}
		require.NotEqual(t, -1, found, "no step has %s", text)
		return found
	}
	deploy := stepWith("flyctl deploy ")
	for _, check := range []string{`=~ ^v[0-9]+(\.[0-9]+)*$ ]]`, "git merge-base --is-ancestor HEAD origin/main",
		"actions/workflows/ci.yml/runs?head_sha=$sha&branch=main&event=push", "grep -n 'CHANGE_ME'", `[ "$app" = "nighttroop-$ENVIRONMENT" ]`, "flyctl secrets list"} {
		require.Less(t, stepWith(check), deploy, "%s is checked before the deploy", check)
	}
	require.Contains(t, job.Steps[stepWith("actions/workflows/ci.yml")].Run, `"completed success") echo`)
	require.Greater(t, stepWith(`/health`), deploy)
	require.Greater(t, stepWith(`/ready`), deploy)
	require.Contains(t, job.Steps[stepWith(`/ready`)].Run, `"ok $TAG running ok"`)
	require.Greater(t, stepWith("flyctl machine list"), deploy)

	command := strings.Join(strings.Fields(job.Steps[deploy].Run), " ")
	for _, option := range []string{`--app "$APP"`, `--config "$CONFIG"`, "--build-target flyio", "--ha=false",
		"--strategy rolling", `--build-arg VERSION="$TAG"`} {
		require.Contains(t, command, option)
	}
	text := withoutComments(t, productionWorkflow)
	require.Contains(t, text, "CONFIG: docs/deploy/prod_flyio/${{ matrix.environment }}.fly.toml")
	require.Contains(t, text, "FLY_API_TOKEN: ${{ secrets.PRODUCTION_FLY_API_TOKEN }}")
	// Staging's token and target never deploy production, and production's token never deploys staging
	require.NotContains(t, text, "secrets.FLY_API_TOKEN")
	require.NotContains(t, strings.ToLower(text), "staging")
	// The workflow never lets a server with no control admin start new
	require.NotContains(t, text, "ALLOW_SETUP")
	require.NotContains(t, withoutComments(t, stagingWorkflow), "PRODUCTION")
}
