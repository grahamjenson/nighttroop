package controldb

import "nighttroop.t1d.nz/utils/levels"

// StorageLevels are the levels of a site's storage and what the server does at each (site_storage in
// utils/levels/levels.yml, drawn in docs/levels.md). Code that treats a site by the size of its DB asks StorageLevels
// for a trait of the site's level, not for a factor of its own.
var StorageLevels = levels.Of("site_storage")

// StorageLevel is the level of a site's storage (StorageLevels), from the size of its DB and its size limit, in KB.
// A site whose size is not known is within its limit.
func StorageLevel(sizeKB *int64, limitKB int64) string {
	if sizeKB == nil {
		return StorageLevels.Level(0)
	}
	return StorageLevelOf(float64(*sizeKB), limitKB)
}

// StorageLevelOf is StorageLevel of a size that is not a whole number of KB, as a DB without its free pages
func StorageLevelOf(sizeKB float64, limitKB int64) string {
	return StorageLevels.Level(sizeKB / float64(limitKB))
}

// StorageLevel is the level of the site's storage, from the size of its DB as it was last measured
func (s *Site) StorageLevel() string { return StorageLevel(s.EstimatedDbSizeKb, s.MaxDBSizeKB()) }

// WritesRefusedFromKB is the size over which a site with the size limit has its writes refused, in KB
func WritesRefusedFromKB(limitKB int64) int64 {
	return int64(StorageLevels.Start(StorageLevels.With("writes_refused")[0]) * float64(limitKB))
}
