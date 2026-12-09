package api_test

import (
	"archive/tar"
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pierrec/lz4/v4"
	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/background/backup_sites"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/logsdb"
	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/s3utils"
	"nighttroop.t1d.nz/utils/security"
)

// backupSites is a server with KEY_SETS, 2027A, which the control DB records as the primary, and 2028A, and three
// sites with a backup in S3 that 2027A encrypted: two live sites, and one that is archived, whose only copy is its
// archive in S3. at is where each one's backup is in S3.
type backupSites struct {
	*rollSite
	live, second, archived string
	at                     map[string]string
}

func newBackupSites(t *testing.T) *backupSites {
	s := &backupSites{rollSite: recorded2027A(t), at: map[string]string{}}
	s.live = s.site.SiteDB.Subdomain
	for _, id := range []*string{&s.second, &s.archived} {
		site, err := s.controlDB.CreateSite(t.Context())
		require.NoError(t, err)
		*id = site.SiteDB.Subdomain
	}
	backup_sites.SetupBackupSiteJob(s.controlDB, s.config, s.s3).BackupSitesNotUploaded(t.Context())
	require.NoError(t, s.controlDB.ArchiveSite(t.Context(), s.archived, s.s3.UploadFilesToS3))
	// The archive is only in S3, as on a server that was restored since
	require.NoError(t, os.Remove(sitedb.GetBackupPath(s.archived, s.config)))
	s.at[s.live], s.at[s.second] = sitedb.GetS3SitePath(s.live, s.config), sitedb.GetS3SitePath(s.second, s.config)
	s.at[s.archived] = sitedb.GetS3ArchivePath(s.archived, s.config)
	return s
}

// object is the object at the key in S3, as S3 keeps it, or nil with none
func (s *backupSites) object(key string) []byte {
	resp, err := http.Get(s.config.S3URL + "/" + s.config.S3Bucket + "/" + key)
	require.NoError(s.t, err)
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	require.Equal(s.t, http.StatusOK, resp.StatusCode)
	raw, err := io.ReadAll(resp.Body)
	require.NoError(s.t, err)
	return raw
}

// put keeps raw at the key in S3, or with nil removes what is there
func (s *backupSites) put(key string, raw []byte) {
	method := http.MethodPut
	if raw == nil {
		method = http.MethodDelete
	}
	req, err := http.NewRequest(method, s.config.S3URL+"/"+s.config.S3Bucket+"/"+key, bytes.NewReader(raw))
	require.NoError(s.t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(s.t, err)
	resp.Body.Close()
	require.Less(s.t, resp.StatusCode, 300)
}

// objects are the backups of the three sites as S3 keeps them, by site
func (s *backupSites) objects() map[string]string {
	objects := map[string]string{}
	for site, key := range s.at {
		objects[site] = string(s.object(key))
		require.NotEmpty(s.t, objects[site], "the backup of %s is in S3", site)
	}
	return objects
}

// restored is the DB in the site's backup, as a server that has only KEY_SETS and the generations with the names
// restores it, and the error if it does not
func (s *backupSites) restored(site string, names ...string) ([]byte, error) {
	cfg := *s.config
	cfg.Security = security.NewSecurityConfig("", consts.Test, cfg.HostName, false)
	generations := []*security.Generation{s.generations[0]}
	for _, generation := range s.generations[1:] {
		if len(names) > 0 && generation.Name == names[len(names)-1] || len(names) > 1 && generation.Name == names[0] {
			generations = append(generations, generation)
		}
	}
	require.NoError(s.t, cfg.Security.UseKeySets(generations, security.KeySets{}))
	out := filepath.Join(s.t.TempDir(), "restored")
	_, found, err := s3utils.NewS3Client(&cfg).DownloadFilesFromS3(s.t.Context(), s.at[site], out)
	if err != nil {
		return nil, err
	}
	require.True(s.t, found)
	held, err := os.ReadFile(filepath.Join(out, site+".sqlite"))
	require.NoError(s.t, err)
	require.NotEmpty(s.t, held)
	return held, nil
}

// backupEvents are the attributes of the events of moves of backups, newest first
func (s *backupSites) backupEvents() []string {
	events, err := s.controlDB.Logs.Queries.SearchEvents(s.t.Context(), logsdb.SearchEventsParams{Type: new("key_set_backups_migrated"), Limit: 20})
	require.NoError(s.t, err)
	attributes := []string{}
	for _, event := range events {
		attributes = append(attributes, *event.Attributes)
	}
	return attributes
}

// A control admin moves the backups in S3 to the primary generation on the Keys page (docs/deploy/roll_keys.md), with
// two actions: one site, and all sites. Each backup then decrypts on a server that has only the primary generation,
// and holds what it held. A live site gets a new backup. An archived site's archive, whose only copy is in S3, is
// encrypted again, and the site is restored from it. The move of one site leaves each other object as it is, and so
// does a move with nothing to move. A read only admin, a site that is not there, and a server without S3 are refused
// and change nothing.
func TestMigrateBackups(t *testing.T) {
	s := newBackupSites(t)
	admin := consts.FIRST_ADMIN_NAME
	archive, err := s.restored(s.archived, "2027A")
	require.NoError(t, err)
	s.promoted("2028A")
	before := s.objects()
	for site := range s.at {
		_, err := s.restored(site, "2028A")
		require.Error(t, err, "2027A encrypted the backup of %s, and 2028A alone does not read it", site)
	}

	// Refusals change nothing
	_, err = s.controlDB.CreateControlIdentity(t.Context(), "reader", consts.ControlRoleRead, nil)
	require.NoError(t, err)
	time.Sleep(2 * time.Millisecond) // a JWT issued in the millisecond its credentials were made is refused
	status, _ := s.control(consts.ControlRoleRead, "reader", http.MethodPost, "/keys/backups/sites")
	require.Equal(t, http.StatusForbidden, status)
	status, _ = s.control(consts.ControlRoleRead, "reader", http.MethodPost, "/keys/backups/sites/"+s.live)
	require.Equal(t, http.StatusForbidden, status)
	for _, path := range []string{"/keys/backups/sites/nosuchsi", "/keys/migrate/sites/nosuchsi"} {
		status, body := s.control(consts.ControlRoleAdmin, admin, http.MethodPost, path)
		require.Equal(t, http.StatusNotFound, status, "%s: %s", path, body)
	}
	s.config.Status.S3Working = false
	status, body := s.control(consts.ControlRoleAdmin, admin, http.MethodPost, "/keys/backups/sites")
	require.Equal(t, http.StatusBadRequest, status, body)
	require.Contains(t, body, "S3 is off")
	require.False(t, s.keys().S3)
	s.config.Status.S3Working = true
	require.True(t, s.keys().S3)
	require.Nil(t, s.keys().Migration)
	require.Equal(t, before, s.objects())
	require.Empty(t, s.backupEvents())

	// One site: its backup is made again with 2028A, and each other object is as it was
	require.Equal(t, security.KeyMigration{By: admin, Scope: "backup", Site: s.live, To: "2028A", Moved: 1, Sites: 1, SitesDone: 1}, s.migrate("/keys/backups/sites/"+s.live))
	one := s.objects()
	require.NotEqual(t, before[s.live], one[s.live])
	require.Equal(t, before[s.second], one[s.second])
	require.Equal(t, before[s.archived], one[s.archived])
	_, err = s.restored(s.live, "2028A")
	require.NoError(t, err)
	require.JSONEq(t, `{"by": "admin", "scope": "backup", "site": "`+s.live+`", "from": "", "to": "2028A", "moved": 1, "sites": 1, "sites_done": 1}`, s.backupEvents()[0])
	require.Len(t, s.migratedEvents(), 0, "a move of backups is not an event of a move of stored secrets")

	// All sites: the two that are left are moved, and the one that 2028A encrypted is left as it is
	require.Equal(t, security.KeyMigration{By: admin, Scope: "backups", To: "2028A", Moved: 2, Sites: 3, SitesDone: 3}, s.migrate("/keys/backups/sites"))
	all := s.objects()
	require.Equal(t, one[s.live], all[s.live])
	require.NotEqual(t, one[s.second], all[s.second])
	require.NotEqual(t, one[s.archived], all[s.archived])
	for site := range s.at {
		_, err := s.restored(site, "2028A")
		require.NoError(t, err, "2028A alone reads the backup of %s", site)
	}
	// The archive holds what it held
	moved, err := s.restored(s.archived, "2028A")
	require.NoError(t, err)
	require.Equal(t, archive, moved)

	// With nothing to move, a move writes nothing
	require.Equal(t, security.KeyMigration{By: admin, Scope: "backups", To: "2028A", Sites: 3, SitesDone: 3}, s.migrate("/keys/backups/sites"))
	require.Equal(t, all, s.objects())
	require.Len(t, s.backupEvents(), 3)

	// A server that has only KEY_SETS and 2028A restores the archived site from S3, and its people sign in
	s.useKeySets("2028A")
	require.NoError(t, s.controlDB.HydrateSite(t.Context(), s.archived, s.s3.DownloadFilesFromS3))
	site, err := s.controlDB.Queries.GetSiteInAnyState(t.Context(), controldb.GetSiteInAnyStateParams{ID: s.archived})
	require.NoError(t, err)
	require.Equal(t, "live", site.State)
	siteDB, _, err := s.controlDB.GetSite(t.Context(), s.archived)
	require.NoError(t, err)
	require.NotNil(t, siteDB)
}

// One move runs at a time, of stored secrets or of backups, and a promote stops a move of backups: each backup is
// still read, some under each generation. A new move takes the rest to the new primary.
func TestPromoteDuringMigrateBackups(t *testing.T) {
	s := newBackupSites(t)
	admin := consts.FIRST_ADMIN_NAME
	s.promoted("2028A")
	// A move waits a second after each backup that it writes again
	db.KeyMigratePause = time.Second
	t.Cleanup(func() { db.KeyMigratePause = time.Millisecond })
	status, body := s.control(consts.ControlRoleAdmin, admin, http.MethodPost, "/keys/backups/sites")
	require.Equal(t, http.StatusOK, status, body)
	require.Eventually(t, func() bool { return s.keys().Migration.Moved > 0 }, 10*time.Second, 5*time.Millisecond)
	for _, path := range []string{"/keys/backups/sites", "/keys/backups/sites/" + s.live, "/keys/migrate/control"} {
		status, body := s.control(consts.ControlRoleAdmin, admin, http.MethodPost, path)
		require.Equal(t, http.StatusBadRequest, status, "%s: %s", path, body)
		require.Contains(t, body, "a move to the primary generation is already running")
	}

	// 2027A is promoted again while it waits
	s.promoted("2027A")
	require.Eventually(t, func() bool { return !s.keys().Migration.Running }, 10*time.Second, 5*time.Millisecond)
	require.Equal(t, security.KeyMigration{By: admin, Scope: "backups", To: "2028A", Moved: 1, Sites: 3, SitesDone: 1, Stopped: true}, *s.keys().Migration)
	under2027, under2028 := 0, 0
	for site := range s.at {
		if _, err := s.restored(site, "2027A"); err == nil {
			under2027++
		}
		if _, err := s.restored(site, "2028A"); err == nil {
			under2028++
		}
		_, err := s.restored(site, "2027A", "2028A")
		require.NoError(t, err)
	}
	require.Equal(t, []int{2, 1}, []int{under2027, under2028})

	// A new move takes the one to 2027A, the primary now
	db.KeyMigratePause = time.Millisecond
	require.Equal(t, security.KeyMigration{By: admin, Scope: "backups", To: "2027A", Moved: 1, Sites: 3, SitesDone: 3}, s.migrate("/keys/backups/sites"))
	for site := range s.at {
		_, err := s.restored(site, "2027A")
		require.NoError(t, err)
	}
}

// A backup that cannot be moved does not stop a move of all sites: an archive that S3 holds cut short is left as it
// is, the other sites are moved, and the move ends as stopped, with the site in the log
func TestMigrateBackupsPassesABackupItCannotMove(t *testing.T) {
	s := newBackupSites(t)
	s.promoted("2028A")
	cut := s.object(s.at[s.archived])
	cut = cut[:len(cut)/2]
	s.put(s.at[s.archived], cut)

	require.Equal(t, security.KeyMigration{By: consts.FIRST_ADMIN_NAME, Scope: "backups", To: "2028A", Moved: 2, Sites: 3, SitesDone: 2, Stopped: true}, s.migrate("/keys/backups/sites"))
	require.Equal(t, cut, s.object(s.at[s.archived]), "the archive is not replaced by a copy that is not whole")
	for _, site := range []string{s.live, s.second} {
		_, err := s.restored(site, "2028A")
		require.NoError(t, err)
	}
	leftovers, err := filepath.Glob(filepath.Join(filepath.Dir(sitedb.GetBackupPath(s.archived, s.config)), ".*"))
	require.NoError(t, err)
	require.Empty(t, leftovers, "the copy made here is removed")
}

// An archive kept as backups were before, a tar compressed as a whole at its legacy key, is encrypted again where it
// is, in the format it has, and a server that has only the primary generation restores it
func TestMigrateBackupsMovesALegacyArchive(t *testing.T) {
	s := newBackupSites(t)
	key := s3utils.LegacyKey(s.at[s.archived])
	content := bytes.Repeat([]byte("glucose "), 10_000)
	var legacy bytes.Buffer
	enc, err := s.config.Security.EncryptingWriterFor(&legacy, key)
	require.NoError(t, err)
	lz := lz4.NewWriter(enc)
	tw := tar.NewWriter(lz)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: s.archived + ".sqlite", Mode: 0o600, Size: int64(len(content)), Typeflag: tar.TypeReg}))
	_, err = tw.Write(content)
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, lz.Close())
	require.NoError(t, enc.Close())
	s.put(key, legacy.Bytes())
	s.put(s.at[s.archived], nil)
	s.promoted("2028A")
	_, err = s.restored(s.archived, "2028A")
	require.Error(t, err)

	require.Equal(t, security.KeyMigration{By: consts.FIRST_ADMIN_NAME, Scope: "backup", Site: s.archived, To: "2028A", Moved: 1, Sites: 1, SitesDone: 1}, s.migrate("/keys/backups/sites/"+s.archived))
	require.Nil(t, s.object(s.at[s.archived]))
	require.NotEqual(t, legacy.Bytes(), s.object(key))
	held, err := s.restored(s.archived, "2028A")
	require.NoError(t, err)
	require.Equal(t, content, held)
}
