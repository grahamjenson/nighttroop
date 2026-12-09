package replica_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/replica"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/s3utils"
	"nighttroop.t1d.nz/utils/security"
	"nighttroop.t1d.nz/utils/testutils"
)

// The control DB's writes reach its replica, also those made just before it closes, before Litestream first read it,
// and restore to a DB with them
func TestControlWritesReachItsReplica(t *testing.T) {
	cfg, s3 := testutils.ReplicatedConfig(t)
	control, err := controldb.NewDB(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { control.Close() })
	r := replica.New(cfg, s3)
	require.NoError(t, r.Start(t.Context(), control.Path))
	_, err = control.Queries.CreateSite(t.Context(), controldb.CreateSiteParams{ID: "replicat", BackupKeyHash: "hash"})
	require.NoError(t, err)
	require.NoError(t, r.Close(context.Background()))
	require.NotEmpty(t, testutils.ControlReplicaFiles(t, cfg, s3))

	restored := filepath.Join(t.TempDir(), "controldb.sqlite")
	found, err := r.Restore(t.Context(), restored)
	require.NoError(t, err)
	require.True(t, found)
	db, err := controldb.OpenSqliteDB(restored, 0)
	require.NoError(t, err)
	defer db.Close()
	_, err = controldb.New(db).GetSiteInAnyState(t.Context(), controldb.GetSiteInAnyStateParams{ID: "replicat"})
	require.NoError(t, err)
}

// Replicating logs none of Litestream's routine logs, such as each second's sync, which the server's logs would be full of
func TestReplicatingLogsNoRoutineLogs(t *testing.T) {
	cfg, s3 := testutils.ReplicatedConfig(t)
	control, err := controldb.NewDB(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { control.Close() })
	// After the test config, which sets the default logger as the server does
	var logs bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(before) })
	r := replica.New(cfg, s3)
	require.NoError(t, r.Start(t.Context(), control.Path))
	_, err = control.Queries.CreateSite(t.Context(), controldb.CreateSiteParams{ID: "quietsit", BackupKeyHash: "hash"})
	require.NoError(t, err)
	// Litestream's own sync, each second, sends it
	require.Eventually(t, func() bool { return len(testutils.ControlReplicaFiles(t, cfg, s3)) > 0 }, 10*time.Second, 100*time.Millisecond)
	require.NoError(t, r.Close(context.Background()))
	require.NotContains(t, logs.String(), "system=store")
}

// A control DB with no replica, as on a new server, is not found
func TestRestoreWithoutAReplica(t *testing.T) {
	cfg, s3 := testutils.ReplicatedConfig(t)
	found, err := replica.New(cfg, s3).Restore(t.Context(), filepath.Join(t.TempDir(), "controldb.sqlite"))
	require.NoError(t, err)
	require.False(t, found)
}

// Over HTTPS S3 encrypts the replica with the server's key (SSE-C), and over HTTP, as the development MinIO is, not
// at all, as S3 refuses SSE-C over HTTP
func TestReplicaIsEncryptedOverHTTPS(t *testing.T) {
	t.Setenv("AWS_CA_BUNDLE", "")
	cfg := *testutils.GetTestServerConfig()
	cfg.S3URL = "https://s3.example.com"
	bucket := s3utils.NewS3Client(&cfg)
	client := replica.Client(&cfg, bucket, true)
	require.Equal(t, "AES256", client.SSECustomerAlgorithm)
	key, err := base64.StdEncoding.DecodeString(client.SSECustomerKey)
	require.NoError(t, err)
	require.Len(t, key, 32)
	require.Equal(t, "localhost/litestream/control", client.Path)
	require.NoError(t, client.Init(t.Context()), "the client takes the key")

	require.Empty(t, replica.Client(&cfg, bucket, false).SSECustomerKey)
}

// Without S3 nothing is replicated or restored
func TestNoReplicaWithoutS3(t *testing.T) {
	cfg := *testutils.GetTestServerConfig()
	require.False(t, cfg.Status.S3Working)
	r := replica.New(&cfg, s3utils.NewS3Client(&cfg))
	require.Nil(t, r)
	path := filepath.Join(t.TempDir(), "controldb.sqlite")
	require.NoError(t, r.Start(t.Context(), path))
	found, err := r.Restore(t.Context(), path)
	require.NoError(t, err)
	require.False(t, found)
	require.NoError(t, r.Close(t.Context()))
	require.NoFileExists(t, path)
}

// A replica that is abandoned, as when another server took this server's S3 lock, sends nothing more, not the writes
// made before it nor those after, and closing it then does nothing
func TestAbandonSendsNothingMore(t *testing.T) {
	cfg, s3 := testutils.ReplicatedConfig(t)
	control, err := controldb.NewDB(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { control.Close() })
	r := replica.New(cfg, s3)
	require.NoError(t, r.Start(t.Context(), control.Path))
	_, err = control.Queries.CreateSite(t.Context(), controldb.CreateSiteParams{ID: "replicat", BackupKeyHash: "hash"})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(testutils.ControlReplicaFiles(t, cfg, s3)) > 0 }, 10*time.Second, 100*time.Millisecond)

	_, err = control.Queries.CreateSite(t.Context(), controldb.CreateSiteParams{ID: "notsent1", BackupKeyHash: "hash"})
	require.NoError(t, err)
	r.Abandon()
	sent := testutils.ControlReplicaFiles(t, cfg, s3)
	_, err = control.Queries.CreateSite(t.Context(), controldb.CreateSiteParams{ID: "notsent2", BackupKeyHash: "hash"})
	require.NoError(t, err)
	time.Sleep(2 * time.Second) // two of Litestream's syncs
	require.NoError(t, r.Close(context.Background()))
	require.Equal(t, sent, testutils.ControlReplicaFiles(t, cfg, s3))

	var off *replica.Replica
	off.Abandon()
}

// replicated is a replica that a control DB with the site "replicat" was replicated to, and that DB's path
func replicated(t *testing.T) (*replica.Replica, string) {
	cfg, s3 := testutils.ReplicatedConfig(t)
	control, err := controldb.NewDB(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { control.Close() })
	r := replica.New(cfg, s3)
	require.NoError(t, r.Start(t.Context(), control.Path))
	_, err = control.Queries.CreateSite(t.Context(), controldb.CreateSiteParams{ID: "replicat", BackupKeyHash: "hash"})
	require.NoError(t, err)
	require.NoError(t, r.Close(context.Background()))
	return r, control.Path
}

// another is a DB at a new path that the replica is not of, as one made while S3 was off
func another(t *testing.T) string {
	path := filepath.Join(t.TempDir(), "controldb.sqlite")
	require.NoError(t, os.WriteFile(path, []byte("another DB"), 0o600))
	require.NoError(t, os.WriteFile(path+"-wal", []byte("its log"), 0o600))
	return path
}

func neverSetUp() (bool, error) { return false, nil }
func setUp() (bool, error)      { return true, nil }

// A control DB is its replica's once it has replicated to it or was restored from it, and a DB made apart from it is
// not, nor is one that belongs to a replica somewhere else
func TestReplicaOwnsTheDBItIsOf(t *testing.T) {
	r, path := replicated(t)
	require.True(t, r.Owns(path), "the DB that replicated to it")
	replicate, err := r.Adopt(t.Context(), path, func() (bool, error) { t.Fatal("its own DB is not checked"); return false, nil })
	require.NoError(t, err)
	require.True(t, replicate)

	restored := filepath.Join(t.TempDir(), "controldb.sqlite")
	found, err := r.Restore(t.Context(), restored)
	require.NoError(t, err)
	require.True(t, found)
	require.True(t, r.Owns(restored), "the DB restored from it")

	apart := another(t)
	require.False(t, r.Owns(apart), "a DB made apart from it")
	require.NoError(t, os.WriteFile(apart+".replica", []byte("https://s3.example.com/other/host/litestream/control"), 0o600))
	require.False(t, r.Owns(apart), "a DB of a replica somewhere else")
}

// A control DB never set up, made while S3 was off, is not replicated over the replica: it is moved aside, with its
// log, and the replica restored in its place
func TestAdoptRestoresOverADBNeverSetUp(t *testing.T) {
	r, _ := replicated(t)
	path := another(t)
	replicate, err := r.Adopt(t.Context(), path, neverSetUp)
	require.NoError(t, err)
	require.True(t, replicate)
	require.True(t, r.Owns(path))
	require.NoFileExists(t, path+"-wal", "its log is not left beside the restored DB")
	require.NoFileExists(t, path+".restoring")

	db, err := controldb.OpenSqliteDB(path, 0)
	require.NoError(t, err)
	defer db.Close()
	_, err = controldb.New(db).GetSiteInAnyState(t.Context(), controldb.GetSiteInAnyStateParams{ID: "replicat"})
	require.NoError(t, err, "the replica's DB is in its place")
	aside, err := filepath.Glob(path + ".replaced-*")
	require.NoError(t, err)
	require.Len(t, aside, 2, "the DB and its log are kept")
}

// A control DB that was set up apart from the replica is left as it is and not replicated, so neither is lost
func TestAdoptLeavesADBSetUpApart(t *testing.T) {
	r, _ := replicated(t)
	path := another(t)
	replicate, err := r.Adopt(t.Context(), path, setUp)
	require.NoError(t, err)
	require.False(t, replicate)
	require.False(t, r.Owns(path))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "another DB", string(data))
	require.NoFileExists(t, path+".restoring")
}

// With no replica in S3, as on a server that gets S3 for the first time, the DB here is the replica's first
func TestAdoptWithoutAReplica(t *testing.T) {
	cfg, s3 := testutils.ReplicatedConfig(t)
	r := replica.New(cfg, s3)
	path := another(t)
	replicate, err := r.Adopt(t.Context(), path, func() (bool, error) { t.Fatal("there is no replica to choose from"); return false, nil })
	require.NoError(t, err)
	require.True(t, replicate)
	require.True(t, r.Owns(path))

	var off *replica.Replica
	replicate, err = off.Adopt(t.Context(), path, setUp)
	require.NoError(t, err)
	require.True(t, replicate, "without S3 there is nothing to check")
}

// A control DB that does not open is restored from its replica, once: the one that did not open is kept beside it
// with its log, and while it is kept a later one that does not open is left as it is
func TestRestoreOverADBThatDoesNotOpen(t *testing.T) {
	r, _ := replicated(t)
	path := another(t)
	restored, err := r.RestoreOver(t.Context(), path)
	require.NoError(t, err)
	require.True(t, restored)
	db, err := controldb.OpenSqliteDB(path, 0)
	require.NoError(t, err)
	_, err = controldb.New(db).GetSiteInAnyState(t.Context(), controldb.GetSiteInAnyStateParams{ID: "replicat"})
	require.NoError(t, err, "the replica's DB is in its place")
	require.NoError(t, db.Close())
	require.True(t, r.Owns(path))
	kept, err := filepath.Glob(path + ".unopened-*")
	require.NoError(t, err)
	require.Len(t, kept, 2, "the DB that did not open and its log are kept")

	require.NoError(t, os.WriteFile(path, []byte("damaged again"), 0o600))
	restored, err = r.RestoreOver(t.Context(), path)
	require.NoError(t, err)
	require.False(t, restored, "it is restored once, so restarts do not fill the disk with copies")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "damaged again", string(data))
}

// With no replica a control DB that does not open is put back as it was, and without S3 nothing is done
func TestRestoreOverWithoutAReplica(t *testing.T) {
	cfg, s3 := testutils.ReplicatedConfig(t)
	path := another(t)
	restored, err := replica.New(cfg, s3).RestoreOver(t.Context(), path)
	require.NoError(t, err)
	require.False(t, restored)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "another DB", string(data))
	require.FileExists(t, path+"-wal")
	kept, err := filepath.Glob(path + ".unopened-*")
	require.NoError(t, err)
	require.Empty(t, kept)

	var off *replica.Replica
	restored, err = off.RestoreOver(t.Context(), path)
	require.NoError(t, err)
	require.False(t, restored)
}

// A restore by hand finds the replica and writes nothing to the bucket: no test object, and no S3 lock, which a
// running server holds
func TestRestoreByHandOnlyReadsTheBucket(t *testing.T) {
	cfg, s3 := testutils.ReplicatedConfig(t)
	control, err := controldb.NewDB(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { control.Close() })
	r := replica.New(cfg, s3)
	require.NoError(t, r.Start(t.Context(), control.Path))
	require.NoError(t, r.Close(context.Background()))

	bucket, err := url.Parse(cfg.S3URL)
	require.NoError(t, err)
	var writes atomic.Int64
	reads := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writes.Add(1)
		}
		httputil.NewSingleHostReverseProxy(bucket).ServeHTTP(w, r)
	}))
	t.Cleanup(reads.Close)
	byHand := *cfg
	byHand.S3URL = reads.URL

	path := filepath.Join(t.TempDir(), "controldb.sqlite")
	require.NoError(t, replica.RestoreByHand(t.Context(), &byHand, path))
	require.FileExists(t, path)
	require.Zero(t, writes.Load())
	require.ErrorContains(t, replica.RestoreByHand(t.Context(), &byHand, ""), "give the path")
}

// sseS3 puts in front of cfg's S3 one that, as S3 does, sends an object only with the SSE-C key it was put with, and
// is how many requests it refused
func sseS3(t *testing.T, cfg *config.ServerConfig) (*s3utils.S3Client, *atomic.Int64) {
	bucket, err := url.Parse(cfg.S3URL)
	require.NoError(t, err)
	const keyMD5 = "X-Amz-Server-Side-Encryption-Customer-Key-Md5"
	var putWith sync.Map
	refused := &atomic.Int64{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			putWith.Store(r.URL.Path, r.Header.Get(keyMD5))
		} else if with, put := putWith.Load(r.URL.Path); put && with != r.Header.Get(keyMD5) {
			refused.Add(1)
			http.Error(w, "<Error><Code>AccessDenied</Code></Error>", http.StatusForbidden)
			return
		}
		httputil.NewSingleHostReverseProxy(bucket).ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	cfg.S3URL = server.URL
	return s3utils.NewS3Client(cfg), refused
}

// A restore of the control DB, by the server or by cmd/keysets/restore_replica.go, tries the replica key of each
// generation of keys: the replica made with KEY_SETS' restores when another generation is there, and when another
// is the replica generation, as the record of which one is in the control DB that is restored
func TestRestoreTriesEachGenerationsReplicaKey(t *testing.T) {
	cfg, _ := testutils.ReplicatedConfig(t)
	cfg.Security = security.NewSecurityConfig("", consts.Test, cfg.HostName, false)
	s3, refused := sseS3(t, cfg)
	generations := testutils.KeyGenerations(t, "2027A")
	control, err := controldb.NewDB(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { control.Close() })
	r := replica.New(cfg, s3)
	replica.EncryptOverHTTP(r)
	require.NoError(t, r.Start(t.Context(), control.Path))
	_, err = control.Queries.CreateSite(t.Context(), controldb.CreateSiteParams{ID: "replicat", BackupKeyHash: "hash"})
	require.NoError(t, err)
	require.NoError(t, r.Close(context.Background()))

	for name, record := range map[string]security.KeySets{"another generation is there": {}, "another is the replica generation": {Replica: "2027A"}} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, cfg.Security.UseKeySets(generations, record))
			refusedBefore := refused.Load()
			restored := filepath.Join(t.TempDir(), "controldb.sqlite")
			found, err := r.Restore(t.Context(), restored)
			require.NoError(t, err)
			require.True(t, found)
			db, err := controldb.OpenSqliteDB(restored, 0)
			require.NoError(t, err)
			defer db.Close()
			_, err = controldb.New(db).GetSiteInAnyState(t.Context(), controldb.GetSiteInAnyStateParams{ID: "replicat"})
			require.NoError(t, err)
			require.Equal(t, record.Replica != "", refused.Load() > refusedBefore, "S3 refused the other generation's key first")
		})
	}
}

// A replica is encrypted with the key of the replica generation the control DB records, which the server knows only
// once the control DB is open, after the replica is made
func TestReplicaIsEncryptedWithTheRecordedGeneration(t *testing.T) {
	cfg, _ := testutils.ReplicatedConfig(t)
	cfg.Security = security.NewSecurityConfig("", consts.Test, cfg.HostName, false)
	s3, refused := sseS3(t, cfg)
	generations := testutils.KeyGenerations(t, "2027A")
	require.NoError(t, cfg.Security.UseKeySets(generations, security.KeySets{}))
	r := replica.New(cfg, s3)
	replica.EncryptOverHTTP(r)
	control, err := controldb.NewDB(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { control.Close() })
	require.NoError(t, cfg.Security.UseKeySets(generations, security.KeySets{Replica: "2027A"}))
	require.NoError(t, r.Start(t.Context(), control.Path))
	require.NoError(t, r.Close(context.Background()))

	// KEY_SETS' key, tried first when nothing is recorded, is refused, and the generation's restores
	require.NoError(t, cfg.Security.UseKeySets(generations, security.KeySets{}))
	found, err := r.Restore(t.Context(), filepath.Join(t.TempDir(), "controldb.sqlite"))
	require.NoError(t, err)
	require.True(t, found)
	require.Positive(t, refused.Load())
}
