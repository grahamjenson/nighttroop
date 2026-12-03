package cmd_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// repo is a throwaway git repository, on main, with a commit of the files given by path
type repo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T, files map[string]string) repo {
	t.Helper()
	r := repo{t, t.TempDir()}
	r.git("init", "--quiet", "--initial-branch=main")
	r.commit(files)
	return r
}

func (r repo) git(args ...string) {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t",
		"GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	require.NoError(r.t, err, "git %v: %s", args, out)
}

// commit writes each file, or deletes one given "", and commits
func (r repo) commit(files map[string]string) {
	r.t.Helper()
	for path, text := range files {
		full := filepath.Join(r.dir, path)
		if text == "" {
			require.NoError(r.t, os.Remove(full))
			continue
		}
		require.NoError(r.t, os.MkdirAll(filepath.Dir(full), 0o700))
		require.NoError(r.t, os.WriteFile(full, []byte(text), 0o600))
	}
	r.git("add", "--all")
	r.git("commit", "--quiet", "--allow-empty", "-m", "a commit")
}

// check runs cmd/check_migrations.sh in the repository against main, giving what it printed and whether it passed
func (r repo) check() (string, bool) {
	r.t.Helper()
	script, err := filepath.Abs("check_migrations.sh")
	require.NoError(r.t, err)
	cmd := exec.Command("bash", script, "main")
	cmd.Dir = r.dir
	out, err := cmd.CombinedOutput()
	if _, failed := err.(*exec.ExitError); err != nil && !failed {
		require.NoError(r.t, err)
	}
	return string(out), err == nil
}

const (
	siteUp   = "data/sql/sitedb/migrations/000001_init_schema.up.sql"
	siteDown = "data/sql/sitedb/migrations/000001_init_schema.down.sql"
	frozen   = "data/sql/MIGRATIONS_FROZEN"
)

func TestCheckMigrations(t *testing.T) {
	first := map[string]string{siteUp: "CREATE TABLE t (id INTEGER);\n", siteDown: "DROP TABLE t;\n",
		"data/sql/controldb/migrations/000001_init_schema.up.sql": "CREATE TABLE c (id INTEGER);\n"}
	second := map[string]string{"data/sql/sitedb/migrations/000002_more.up.sql": "ALTER TABLE t ADD COLUMN more TEXT;\n",
		"data/sql/sitedb/migrations/000002_more.down.sql": "ALTER TABLE t DROP COLUMN more;\n"}
	for _, tt := range []struct {
		name   string
		frozen bool
		// main is a commit to main after the pull request's branch was made, as another pull request merged first
		main, pr map[string]string
		refused  string // what the check prints when it refuses the pull request, or none when it allows it
	}{
		// Until frozen, the first migration can change, but a new one is still numbered after the last
		{name: "not frozen: a migration is edited", pr: map[string]string{siteUp: "CREATE TABLE t (id TEXT);\n"}},
		{name: "not frozen: a migration is deleted", pr: map[string]string{siteDown: ""}},
		{name: "not frozen: a migration is renamed", pr: map[string]string{siteDown: "", "data/sql/sitedb/migrations/000001_init.down.sql": "DROP TABLE t;\n"}},
		{name: "not frozen: the next migration is added", pr: second},
		{name: "not frozen: a migration is added below the last", main: map[string]string{"data/sql/sitedb/migrations/000003_later.up.sql": "SELECT 1;\n"},
			pr: second, refused: "not numbered after the last on main"},
		{name: "the pull request that freezes also edits a migration", pr: map[string]string{frozen: "frozen\n", siteUp: "CREATE TABLE t (id TEXT);\n"}},

		{name: "frozen: no migration changes", frozen: true, pr: map[string]string{"main.go": "package main\n"}},
		{name: "frozen: a migration is edited", frozen: true, pr: map[string]string{siteUp: "CREATE TABLE t (id TEXT);\n"}, refused: "they cannot change:\n" + siteUp},
		{name: "frozen: a down migration is edited", frozen: true, pr: map[string]string{siteDown: "DROP TABLE IF EXISTS t;\n"}, refused: "they cannot change:\n" + siteDown},
		{name: "frozen: a migration is deleted", frozen: true, pr: map[string]string{siteDown: ""}, refused: "they cannot change:\n" + siteDown},
		{name: "frozen: a migration is renamed", frozen: true, pr: map[string]string{siteDown: "", "data/sql/sitedb/migrations/000001_init.down.sql": "DROP TABLE t;\n"},
			refused: "000001_init.down.sql"},
		{name: "frozen: a migration is renamed to the next number", frozen: true, pr: map[string]string{siteUp: "", "data/sql/sitedb/migrations/000002_init_schema.up.sql": "CREATE TABLE t (id INTEGER);\n"},
			refused: "they cannot change:\n" + siteUp},
		{name: "frozen: the next migration is added", frozen: true, pr: second},
		{name: "frozen: the next migration is added, and an old one edited", frozen: true,
			pr: map[string]string{siteUp: "CREATE TABLE t (id TEXT);\n", "data/sql/sitedb/migrations/000002_more.up.sql": "SELECT 1;\n"}, refused: "they cannot change:\n" + siteUp},
		{name: "frozen: a second migration of the last number is added", frozen: true,
			pr: map[string]string{"data/sql/sitedb/migrations/000001_other.up.sql": "SELECT 1;\n"}, refused: "not numbered after the last on main"},
		{name: "frozen: a migration is added below the last", frozen: true, main: map[string]string{"data/sql/sitedb/migrations/000003_later.up.sql": "SELECT 1;\n"},
			pr: second, refused: "not numbered after the last on main"},
		{name: "frozen: another pull request's migration of the same number merged first", frozen: true,
			main: map[string]string{"data/sql/sitedb/migrations/000002_other.up.sql": "SELECT 1;\n"}, pr: second, refused: "not numbered after the last on main"},
		{name: "frozen: another pull request's migration merged first, and this one is numbered after it", frozen: true,
			main: map[string]string{"data/sql/sitedb/migrations/000002_other.up.sql": "SELECT 1;\n"},
			pr:   map[string]string{"data/sql/sitedb/migrations/000003_more.up.sql": "SELECT 1;\n"}},
		{name: "frozen: another DB's migration merged first", frozen: true,
			main: map[string]string{"data/sql/controldb/migrations/000002_other.up.sql": "SELECT 1;\n", "data/sql/controldb/migrations/000003_other.up.sql": "SELECT 1;\n"}, pr: second},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRepo(t, first)
			if tt.frozen {
				r.commit(map[string]string{frozen: "frozen\n"})
			}
			r.git("checkout", "--quiet", "-b", "pr")
			r.commit(tt.pr)
			if tt.main != nil {
				r.git("checkout", "--quiet", "main")
				r.commit(tt.main)
				r.git("checkout", "--quiet", "pr")
			}
			check := func(what string) {
				out, ok := r.check()
				if tt.refused == "" {
					require.True(t, ok, "%s: %s", what, out)
					return
				}
				require.False(t, ok, "%s: %s", what, out)
				require.Contains(t, out, tt.refused, what)
			}
			check("on the pull request's branch")
			// CI checks the pull request merged into its base branch
			if tt.main != nil {
				r.git("merge", "--quiet", "--no-edit", "main")
				check("merged with main, as CI checks it")
			}
		})
	}
}
