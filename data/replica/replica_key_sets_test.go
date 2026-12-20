package replica_test

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/benbjohnson/litestream"
	"github.com/stretchr/testify/require"
	"github.com/superfly/ltx"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/replica"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/s3utils"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/testutils"
)

// rolled is a server with KEY_SETS and KEY_SET_2027A, whose S3 sends an object only with the SSE-C key it was put with
type rolled struct {
	t           *testing.T
	cfg         *config.ServerConfig
	s3          *s3utils.S3Client
	refused     *atomic.Int64
	generations []*security.Generation
}

func newRolled(t *testing.T) *rolled {
	cfg, _ := testutils.ReplicatedConfig(t)
	cfg.Security = security.NewSecurityConfig("", consts.Test, cfg.HostName, false)
	s3, refused := sseS3(t, cfg)
	return &rolled{t, cfg, s3, refused, testutils.KeyGenerations(t, "2027A")}
}

// replica is the server's replica of its control DB, encrypted as over HTTPS
func (s *rolled) replica() *replica.Replica {
	r := replica.New(s.cfg, s.s3)
	replica.EncryptOverHTTP(r)
	return r
}

// start starts the server as a deploy does: with the generations of its environment, KEY_SETS the primary until its
// control DB is open, which is then replicated. It is the error of the replication.
func (s *rolled) start() (*db.ControlDB, error) {
	require.NoError(s.t, s.cfg.Security.UseKeySets(s.generations, security.KeySets{}))
	controlDB, err := db.NewControlDB(s.t.Context(), s.cfg)
	require.NoError(s.t, err)
	s.t.Cleanup(func() { controlDB.Close() })
	return controlDB, controlDB.Replicate(s.t.Context(), s.replica())
}

// run starts the server, which makes a site with the ID and, if a generation is named, promotes it, and stops
func (s *rolled) run(site, promote string) {
	controlDB, err := s.start()
	require.NoError(s.t, err)
	_, err = controlDB.Queries.CreateSite(s.t.Context(), controldb.CreateSiteParams{ID: site, BackupKeyHash: "hash"})
	require.NoError(s.t, err)
	if promote != "" {
		_, err = controlDB.PromoteKeySet(s.t.Context(), promote, "admin")
		require.NoError(s.t, err)
	}
	require.NoError(s.t, controlDB.Close())
}

// settings are the server settings in the control DB at path
func (s *rolled) settings(path string) *controldb.ServerSetting {
	sqlDB, err := controldb.OpenSqliteDB(path, 0)
	require.NoError(s.t, err)
	defer sqlDB.Close()
	settings, err := controldb.New(sqlDB).GetServerSettings(s.t.Context())
	require.NoError(s.t, err)
	return settings
}

// record is the record of the generations in the control DB at path
func (s *rolled) record(path string) security.KeySets {
	record, err := security.ParseKeySets(s.settings(path).KeySetsJson)
	require.NoError(s.t, err)
	return record
}

// files are the files of the replica that the generation makes, at its own path
func (s *rolled) files(generation int) []string {
	client := replica.ClientOf(s.s3, s.generations[generation], true)
	files := []string{}
	for level := range litestream.SnapshotLevel + 1 {
		found, err := litestream.FindLTXFiles(s.t.Context(), client, level, false, func(*ltx.FileInfo) (bool, error) { return true, nil })
		require.NoError(s.t, err)
		for _, info := range found {
			files = append(files, client.Path+"/"+ltx.FormatFilename(info.MinTXID, info.MaxTXID)+info.CreatedAt.String())
		}
	}
	return files
}

// restored is the record of the generations in the control DB that a server with only its environment restores, as
// after its volume is lost, which has each of the sites. S3 refuses no request: each replica is read with its own key.
func (s *rolled) restored(sites ...string) security.KeySets {
	require.NoError(s.t, s.cfg.Security.UseKeySets(s.generations, security.KeySets{}))
	refused := s.refused.Load()
	path := filepath.Join(s.t.TempDir(), "controldb.sqlite")
	found, err := s.replica().Restore(s.t.Context(), path)
	require.NoError(s.t, err)
	require.True(s.t, found)
	sqlDB, err := controldb.OpenSqliteDB(path, 0)
	require.NoError(s.t, err)
	defer sqlDB.Close()
	for _, site := range sites {
		_, err = controldb.New(sqlDB).GetSiteInAnyState(s.t.Context(), controldb.GetSiteInAnyStateParams{ID: site})
		require.NoError(s.t, err, "the restored control DB has the site %s", site)
	}
	require.Equal(s.t, refused, s.refused.Load(), "S3 refused a key")
	return s.record(path)
}

// A server with only KEY_SETS, or with a generation that is not promoted, keeps its replica where it was before
// generations had paths of their own, with KEY_SETS' key
func TestReplicaOfKeySetsIsWhereItWas(t *testing.T) {
	s := newRolled(t)
	s.run("firstsit", "")
	require.NotEmpty(t, s.files(0))
	require.Empty(t, s.files(1), "nothing is at the path of a generation that is not promoted")
	client := replica.Client(s.cfg, s.s3, true)
	require.Equal(t, "localhost/litestream/control", client.Path)
	key, err := s.generations[0].ReplicaKey("control")
	require.NoError(t, err)
	require.Equal(t, key, client.SSECustomerKey)
	require.Equal(t, "localhost/litestream/control-2027A", replica.ClientOf(s.s3, s.generations[1], true).Path)
	require.Equal(t, security.KeySets{}, s.restored("firstsit"))
}

// A promote does not move the replica. The next start does: the replica is then at the primary's path with the
// primary's key, the control DB records it, the replica of before is left as it was, and a restore with only the
// environment gives the control DB as it is now. Promoting back and starting again moves it back.
func TestReplicaFollowsThePrimaryAtStart(t *testing.T) {
	s := newRolled(t)
	s.run("firstsit", "2027A")
	require.Empty(t, s.files(1), "a promote does not move the replica")
	require.Equal(t, security.KeySets{Primary: "2027A"}, s.restored("firstsit"))
	first := s.files(0)

	// The start after the promote moves it, before the server does anything else
	promotedAt := s.settings(controldb.GetPath(s.cfg)).UpdatedAt
	time.Sleep(2 * time.Millisecond)
	controlDB, err := s.start()
	require.NoError(t, err)
	require.NotEmpty(t, s.files(1))
	require.Equal(t, security.KeySets{Primary: "2027A", Replica: "2027A"}, s.record(controlDB.Path))
	// No admin changed the settings: they are as last changed by the one who promoted, when they did
	settings := s.settings(controlDB.Path)
	require.Equal(t, "admin", *settings.UpdatedByIdentityName)
	require.Equal(t, promotedAt, settings.UpdatedAt)
	_, _, replicaGeneration := s.cfg.Security.InUse()
	require.Equal(t, "2027A", replicaGeneration.Name)
	require.NoError(t, controlDB.Close())
	s.run("secondsi", "")
	require.Equal(t, first, s.files(0), "the replica of before is left as it was")
	require.Equal(t, security.KeySets{Primary: "2027A", Replica: "2027A"}, s.restored("firstsit", "secondsi"))

	// The volume is lost: the server restores the newest replica, and replicates on from it
	require.NoError(t, os.RemoveAll(s.cfg.DataDir))
	require.NoError(t, s.cfg.Security.UseKeySets(s.generations, security.KeySets{}))
	found, err := s.replica().Restore(t.Context(), controldb.GetPath(s.cfg))
	require.NoError(t, err)
	require.True(t, found)
	s.run("thirdsit", "")
	require.Equal(t, first, s.files(0))
	s.restored("firstsit", "secondsi", "thirdsit")

	// Promoted back, the next start moves the replica back to KEY_SETS' path, and leaves the one of 2027A
	s.run("fourthsi", security.FirstGeneration)
	second := s.files(1)
	s.run("fifthsit", "")
	require.Equal(t, second, s.files(1))
	require.NotEmpty(t, s.files(0))
	require.Empty(t, slices.DeleteFunc(s.files(0), func(file string) bool { return !slices.Contains(first, file) }), "the stale files at KEY_SETS' path are gone")
	require.Equal(t, security.KeySets{Primary: security.FirstGeneration, Replica: security.FirstGeneration}, s.restored("firstsit", "secondsi", "thirdsit", "fourthsi", "fifthsit"))
}

// A server that stops in a move of the replica always has a replica that restores. Before the first snapshot is at
// the primary's path, the record is unchanged and the replica of before restores. With the snapshot there and no
// record yet, the newest replica restores, and the next start does the move again and records it.
func TestReplicaMoveThatStops(t *testing.T) {
	s := newRolled(t)
	s.run("firstsit", "2027A")
	first := s.files(0)

	// S3 takes no object, so the first snapshot does not arrive: the replication does not start. It refuses with 403,
	// which the S3 client does not retry, so the test does not wait out the retries of a 500.
	working, err := url.Parse(s.cfg.S3URL)
	require.NoError(t, err)
	noPuts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			http.Error(w, "<Error><Code>AccessDenied</Code></Error>", http.StatusForbidden)
			return
		}
		httputil.NewSingleHostReverseProxy(working).ServeHTTP(w, r)
	}))
	t.Cleanup(noPuts.Close)
	s.cfg.S3URL = noPuts.URL
	s.s3 = s3utils.NewS3Client(s.cfg)
	controlDB, err := s.start()
	require.ErrorContains(t, err, "cannot move the replica to the generation 2027A")
	require.Equal(t, security.KeySets{Primary: "2027A"}, s.record(controlDB.Path))
	require.NoError(t, controlDB.Close())
	s.cfg.S3URL = working.String()
	s.s3 = s3utils.NewS3Client(s.cfg)
	require.Empty(t, s.files(1))
	require.Equal(t, first, s.files(0))
	require.Equal(t, security.KeySets{Primary: "2027A"}, s.restored("firstsit"))

	// The snapshot arrives, and the server stops before it records the generation
	require.NoError(t, s.cfg.Security.UseKeySets(s.generations, security.KeySets{}))
	stopped, err := db.NewControlDB(t.Context(), s.cfg)
	require.NoError(t, err)
	t.Cleanup(func() { stopped.Close() })
	_, err = stopped.Queries.CreateSite(t.Context(), controldb.CreateSiteParams{ID: "secondsi", BackupKeyHash: "hash"})
	require.NoError(t, err)
	r := s.replica()
	require.NoError(t, r.Start(t.Context(), stopped.Path))
	r.Abandon()
	require.NoError(t, stopped.Close())
	require.NotEmpty(t, s.files(1))
	require.Equal(t, first, s.files(0))
	require.Equal(t, security.KeySets{Primary: "2027A"}, s.restored("firstsit", "secondsi"), "the newest replica restores")

	// The next start does the move again, and records it
	s.run("thirdsit", "")
	require.Equal(t, first, s.files(0))
	require.Equal(t, security.KeySets{Primary: "2027A", Replica: "2027A"}, s.restored("firstsit", "secondsi", "thirdsit"))
}
