package gen

import "testing"

func TestParseColumnLimitLeavesOutTableConstraints(t *testing.T) {
	for _, line := range []string{
		"    UNIQUE(site_id, type)",
		"    UNIQUE (site_id, type),",
		"    PRIMARY KEY(site_id, name)",
		"    PRIMARY KEY (site_id, name),",
		"    FOREIGN KEY(site_id) REFERENCES sites(id)",
		"    CONSTRAINT one_of CHECK(a IS NULL OR b IS NULL)",
		"    CHECK(start_ms <= end_ms)",
		"    CHECK (start_ms <= end_ms),",
		"    -- UNIQUE(site_id, type) is a comment",
		"",
	} {
		if limit, ok := parseColumnLimit(line); ok {
			t.Errorf("parseColumnLimit(%q) = column %q, want no column", line, limit.column)
		}
	}
}

func TestParseColumnLimitReadsAColumn(t *testing.T) {
	limit, ok := parseColumnLimit("    name TEXT NOT NULL UNIQUE CHECK(length(name) <= 32), -- a site's name")
	if !ok {
		t.Fatal("parseColumnLimit found no column")
	}
	if limit.column != "name" || limit.field != "Name" || !limit.required || limit.maxLength != 32 {
		t.Errorf("parseColumnLimit = %+v, want the required column name of at most 32", limit)
	}
}
