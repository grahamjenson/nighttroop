package replica

import (
	"testing"
	"time"
)

// SyncEvery makes the replicas that a test starts read and send their DB each interval, not each second
func SyncEvery(t *testing.T, interval time.Duration) {
	old := syncInterval
	syncInterval = interval
	t.Cleanup(func() { syncInterval = old })
}

// EncryptOverHTTP makes r encrypt its replica with the server's key (SSE-C) though its S3 is HTTP, as a test's is
func EncryptOverHTTP(r *Replica) {
	r.encrypted = true
}

// ClientOf is the Litestream S3 client of the replica a generation of keys makes
var ClientOf = clientOf
