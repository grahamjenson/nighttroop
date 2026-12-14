package cmd_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// showScreenshots runs cmd/pr_screenshots.sh for a pull request that lists two screenshots the tests saved, one of
// which was also taken before the change, and one they did not, with the screenshots repo at remote and a gh that keeps
// the comment it is given. It gives what the script printed, the comment, and whether it passed.
func showScreenshots(t *testing.T, remote string) (string, string, bool) {
	t.Helper()
	dir, bin := t.TempDir(), t.TempDir()
	saved := filepath.Join(dir, ".test/savedScreenshots/site/summary")
	require.NoError(t, os.MkdirAll(saved, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(saved, "summary.png"), []byte("png"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(saved, "new.png"), []byte("new png"), 0o600))
	before := filepath.Join(dir, ".test/baseScreenshots/site/summary")
	require.NoError(t, os.MkdirAll(before, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(before, "summary.png"), []byte("old png"), 0o600))
	comment := filepath.Join(bin, "comment")
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gh"),
		[]byte("#!/bin/bash\nfor arg in \"$@\"; do case $arg in body=@*) cp \"${arg#body=@}\" \"$COMMENT\" ;; esac; done\n"), 0o700))
	script, err := filepath.Abs("pr_screenshots.sh")
	require.NoError(t, err)
	cmd := exec.Command("bash", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "COMMENT="+comment, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"PR_BODY=What changed.\n\n## Screenshots\n\n- site/summary/summary\n- site/summary/new\n- site/summary/missing\n", "PR_NUMBER=7", "HEAD_SHA=0123456789abcdef",
		"GITHUB_REPOSITORY=owner/repo", "GH_TOKEN=gh", "SCREENSHOTS_TOKEN=token", "SCREENSHOTS_REMOTE="+remote)
	out, err := cmd.CombinedOutput()
	if _, failed := err.(*exec.ExitError); err != nil && !failed {
		require.NoError(t, err)
	}
	body, _ := os.ReadFile(comment)
	return string(out), string(body), err == nil
}

// The listed screenshots the tests saved, and those of them taken before the change, are pushed to the pull request's
// branch of the screenshots repo, and the comment shows them by that commit: before and after, or only after if there is none before
func TestScreenshotsArePushedAndShown(t *testing.T) {
	remote := t.TempDir()
	out, err := exec.Command("git", "init", "--quiet", "--bare", remote).CombinedOutput()
	require.NoError(t, err, "%s", out)
	printed, comment, passed := showScreenshots(t, remote)
	require.True(t, passed, printed)
	require.Contains(t, printed, "Showed 2 screenshots on owner/repo#7, 1 listed not found")
	pushed, err := exec.Command("git", "-C", remote, "ls-tree", "-r", "--name-only", "pr-7").CombinedOutput()
	require.NoError(t, err, "%s", pushed)
	require.Equal(t, "before/site/summary/summary.png\nsite/summary/new.png\nsite/summary/summary.png\n", string(pushed))
	commit, err := exec.Command("git", "-C", remote, "rev-parse", "pr-7").Output()
	require.NoError(t, err)
	url := "https://raw.githubusercontent.com/grahamjenson/nighttroop-screenshots/" + string(commit[:len(commit)-1])
	require.Contains(t, comment, "**site/summary/summary**\n\n| Before | After |\n| --- | --- |\n"+
		"| ![site/summary/summary before]("+url+"/before/site/summary/summary.png) | ![site/summary/summary]("+url+"/site/summary/summary.png) |\n")
	require.Contains(t, comment, "**site/summary/new**\n\nThere is no screenshot of this name before the change.\n\n![site/summary/new]("+url+"/site/summary/new.png)\n")
	require.Contains(t, comment, "- `site/summary/missing`")
}

// A push that fails, as with a SCREENSHOTS_TOKEN that expired, does not fail the job, whose tests passed: it warns, and
// the comment lists the screenshots and says where they are, with no picture that cannot load
func TestScreenshotsThatCannotBePushedDoNotFailTheJob(t *testing.T) {
	printed, comment, passed := showScreenshots(t, filepath.Join(t.TempDir(), "no-such-repo"))
	require.True(t, passed, printed)
	require.Contains(t, printed, "::warning::The screenshots could not be pushed to grahamjenson/nighttroop-screenshots: check the SCREENSHOTS_TOKEN secret")
	require.Contains(t, comment, "They could not be pushed to grahamjenson/nighttroop-screenshots, so they are not shown. They are in the `screenshots` artifact of this run:\n- `site/summary/summary`\n- `site/summary/new`\n")
	require.NotContains(t, comment, "raw.githubusercontent.com")
	require.Contains(t, comment, "- `site/summary/missing`")
}
