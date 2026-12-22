package controldb

import (
	_ "embed"

	"nighttroop.t1d.nz/utils/statemachine"
)

//go:embed storage_states.yaml
var storageStatesYML []byte

// StorageStates are the states of a site's storage and what the server does in each (storage_states.yaml). Code that
// treats a site by the size of its DB asks StorageStates for a trait of the site's state, not for a factor of its own.
var StorageStates = statemachine.MustLoad(storageStatesYML)

// The size of a site's DB, as a part of its size limit, over which it is in each state
const (
	// NearStoragePercent is how much of its limit a site holds before its pages say that it is near
	NearStoragePercent = 90
	// ThinnedSizeFactor is how many times its limit a site's DB is before the site job thins it harder, as a site
	// that the packaging of its old days does not keep small
	ThinnedSizeFactor = 1.5
	// AbuseSizeFactor is how many times its limit a site's DB is before its writes are limited. The server packages
	// and thins a site near its limit, so a DB far over it is likely bloated on purpose, to hurt the server and its backups.
	AbuseSizeFactor = 3
	// WritesRefusedSizeFactor is how many times its limit a site's DB is before every write that adds to it is
	// refused, rather than slowed as past AbuseSizeFactor, so no site can fill the server's disk however long it writes
	WritesRefusedSizeFactor = 4
)

// StorageState is the state of a site's storage (StorageStates), from the size of its DB and its size limit, in KB.
// A site whose size is not known is in the machine's start: within its limit.
func StorageState(sizeKB *int64, limitKB int64) string {
	if sizeKB == nil {
		return StorageStates.Start
	}
	return StorageStateOf(float64(*sizeKB), limitKB)
}

// StorageStateOf is StorageState of a size that is not a whole number of KB, as a DB without its free pages
func StorageStateOf(sizeKB float64, limitKB int64) string {
	switch limit := float64(limitKB); {
	case sizeKB > WritesRefusedSizeFactor*limit:
		return "full"
	case sizeKB > AbuseSizeFactor*limit:
		return "limited"
	case sizeKB > ThinnedSizeFactor*limit:
		return "thinned"
	case sizeKB > limit:
		return "over"
	case sizeKB*100 >= limit*NearStoragePercent:
		return "near"
	}
	return "within"
}

// StorageState is the state of the site's storage, from the size of its DB as it was last measured
func (s *Site) StorageState() string { return StorageState(s.EstimatedDbSizeKb, s.MaxDBSizeKB()) }
