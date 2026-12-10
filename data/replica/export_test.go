package replica

// EncryptOverHTTP makes r encrypt its replica with the server's key (SSE-C) though its S3 is HTTP, as a test's is
func EncryptOverHTTP(r *Replica) {
	r.encrypted = true
}

// ClientOf is the Litestream S3 client of the replica a generation of keys makes
var ClientOf = clientOf
