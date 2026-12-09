package replica

// EncryptOverHTTP makes r encrypt its replica with the server's key (SSE-C) though its S3 is HTTP, as a test's is
func EncryptOverHTTP(r *Replica) {
	r.encrypted = true
}
