package testutils

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The test config's data folder is the run's own, in the temp folder, so its backups are not left in the test's package,
// and a run removes the folders of the runs of a day ago or more, and no other folder
func TestTestConfigHasADataFolderOfItsOwn(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	old, recent, other := filepath.Join(os.TempDir(), testDataDirs+"old"), filepath.Join(os.TempDir(), testDataDirs+"recent"), filepath.Join(os.TempDir(), "other")
	for _, dir := range []string{old, recent, other} {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "backup"), 0o755))
	}
	for _, dir := range []string{old, other} {
		require.NoError(t, os.Chtimes(dir, time.Now(), time.Now().Add(-25*time.Hour)))
	}

	dir := testDataDir()
	require.Equal(t, os.TempDir(), filepath.Dir(dir))
	require.DirExists(t, dir)
	require.NoDirExists(t, old)
	require.DirExists(t, recent)
	require.DirExists(t, other)
	require.NotEqual(t, dir, testDataDir(), "each run has its own")

	require.Contains(t, GetTestServerConfig().DataDir, testDataDirs)
}
