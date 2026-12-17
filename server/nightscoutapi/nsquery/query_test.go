package nsquery

import (
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/utils/apiutils/apiquery"
)

// Kept first so it is the first parse in this package, like the first requests after a restart
func Test_ConcurrentFirstParse(t *testing.T) {
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 100 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := ParseQueryValues(url.Values{"count": []string{"10"}})
			assert.NoError(t, err)
		}()
	}
	close(start)
	wg.Wait()
}

// We are only going to support a limited set of query params, so each query is checked for all of them
func TestParseQueryValues(t *testing.T) {
	date := "2023-01-01T00:10:00Z"
	tm, err := time.Parse(time.RFC3339, date)
	require.NoError(t, err)
	fields := []string{"date", "value", "type"}
	asc := SortOccurredAtAsc.String()
	tests := []struct {
		name    string
		query   url.Values
		dateGTE string   // "" when not set
		fields  []string // nil when not set
		sort    string   // "" when there is no sort order
		filters bool
	}{
		{"date gte", url.Values{"find[date][$gte]": {date}}, date, nil, "", true},
		{"date gte short", url.Values{"date$gte": {date}}, date, nil, "", true},
		{"date gte in milliseconds", url.Values{"find[date][$gte]": {fmt.Sprintf("%d", tm.UnixMilli())}}, date, nil, "", true},
		{"date gte in seconds", url.Values{"find[date][$gte]": {fmt.Sprintf("%d", tm.Unix())}}, date, nil, "", true},
		{"date gte in another format", url.Values{"find[date][$gte]": {tm.Format(time.DateTime)}}, date, nil, "", true},
		{"date lte", url.Values{"find[date][$lte]": {date}}, "", nil, "", true},
		{"date lte short", url.Values{"date$lte": {date}}, "", nil, "", true},
		{"fields listed", url.Values{"fields": {"date", "value", "type"}}, "", fields, "", false},
		{"fields with commas", url.Values{"fields": {"date,value,type"}}, "", fields, "", false},
		{"fields listed and with commas", url.Values{"fields": {"date,value", "type"}}, "", fields, "", false},
		{"fields with pipes", url.Values{"fields": {"date|value|type"}}, "", fields, "", false},
		{"sort by date", url.Values{"sort": {"date"}}, "", nil, asc, false},
		{"sort by mills", url.Values{"sort": {"mills"}}, "", nil, asc, false},
		{"sort by dateString", url.Values{"sort": {"dateString"}}, "", nil, asc, false},
		{"sort by an invalid field", url.Values{"sort": {"invalid_field"}}, "", nil, "", false},
		{"limit", url.Values{"limit": {"1"}}, "", nil, "", false},
		{"skip", url.Values{"skip": {"1"}}, "", nil, "", false},
		{"nothing", url.Values{}, "", nil, "", false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			query, err := ParseQueryValues(test.query)
			require.NoError(t, err)

			dateGTE := ""
			if query.DateGTE != nil {
				dateGTE = query.DateGTE.Time().UTC().Format(time.RFC3339Nano)
			}
			require.Equal(t, test.dateGTE, dateGTE)

			var fields []string
			if query.Fields != nil {
				fields = query.Fields.ToArray()
			}
			require.Equal(t, test.fields, fields)

			sort := ""
			if order := query.SortOrder(); order != nil {
				sort = order.String()
			}
			require.Equal(t, test.sort, sort)

			require.Equal(t, test.filters, query.HasAnyFilters())
		})
	}
}

// A limit or count is at most a search's worth, and a skip is never negative nor more than MaxQuerySkip, however far a
// client asks to page
func TestQueryLimitAndSkip(t *testing.T) {
	tests := []struct {
		query string
		limit int64
		skip  int64
	}{
		{query: "", limit: apiquery.MaxQueryLimit, skip: 0},
		{query: "limit=20&skip=40", limit: 20, skip: 40},
		{query: "count=20&skip=40", limit: 20, skip: 40},
		{query: "limit=1001", limit: apiquery.MaxQueryLimit, skip: 0},
		{query: "limit=-5&skip=-5", limit: apiquery.MaxQueryLimit, skip: 0},
		{query: "skip=31000", limit: apiquery.MaxQueryLimit, skip: 31000},
		{query: "skip=32001", limit: apiquery.MaxQueryLimit, skip: apiquery.MaxQuerySkip},
		{query: "skip=1000000000", limit: apiquery.MaxQueryLimit, skip: apiquery.MaxQuerySkip},
	}
	for _, test := range tests {
		t.Run(test.query, func(t *testing.T) {
			values, err := url.ParseQuery(test.query)
			require.NoError(t, err)
			queryValues, err := ParseQueryValues(values)
			require.NoError(t, err)
			query := QueryValueToQuery(queryValues)
			require.Equal(t, test.limit, query.Limit)
			require.Equal(t, test.skip, query.Skip)
		})
	}
}

// Each filter a client sends that Nighttroop does not know gives nothing; any other parameter is not a filter
func TestHasUnknownFilter(t *testing.T) {
	tests := []struct {
		key     string
		unknown bool
	}{
		{"find[date][$gte]", false},
		{"date$gte", false},
		{"sort$desc", false},
		{"find[uuid]", false},
		{"rr", false},
		{"secret", false},
		{"now", false},
		{"find[duration][$exists]", false},
		{"find[enteredBy]", false},
		{"find[enteredBy][$ne]", false},
		{"find[$and][0][enteredBy][$ne]", false},
		{"find[$and][12][enteredBy][$ne]", false},
		{"find[uuid_v2]", true},
		{"find[notes]", true},
		{"find[carbs][$exists]", false},
		{"find[sgv][$exists]", true},
		{"find[$and][0][notes][$ne]", true},
		{"find[$or][0][id][$eq]", true},
		{"find[enteredBy][$eq]", false},
		{"notes$eq", true},
		{"enteredBy$ne", true},
	}
	for _, test := range tests {
		t.Run(test.key, func(t *testing.T) {
			query, err := ParseQueryValues(url.Values{test.key: {"1"}})
			require.NoError(t, err)
			require.Equal(t, test.unknown, query.HasUnknownFilter())
		})
	}
}

// A find[field] with no operator is its $eq, as in Nightscout, so xDrip+ finds an entry by find[date]=<ms>; a field
// with no $eq is still not known
func TestParseFindEquals(t *testing.T) {
	tests := []struct {
		field string
		value string
		known bool
	}{
		{"date", "1778970005948", true},
		{"date", "2026-05-16T22:20:05.948Z", true},
		{"dateString", "2026-05-16T22:20:05.948Z", true},
		{"mills", "1778970005948", true},
		{"created_at", "2026-05-16T22:20:05.948Z", true},
		{"created_at", "2026-05-16T22:20", true},
		{"startDate", "1778970005948", true},
		{"type", "sgv", true},
		{"eventType", "Profile Switch", true},
		{"_id", "8c5f0c3a1b2d4e6f9a7b0c1d", true},
		{"identifier", "abc", true},
		{"sgv", "120", true},
		{"mbg", "110", true},
		{"carbs", "45", true},
		{"insulin", "4", true},
		{"duration", "30", true},
		{"enteredBy", "xdrip", true},
		{"name", "Default", true},
		{"device", "xDrip-DexcomG5", true},
		{"notes", "x", false},
		{"srvCreated", "1778970005948", false},
		{"updated_at", "1778970005948", false},
	}
	for _, tt := range tests {
		t.Run(tt.field+"="+tt.value, func(t *testing.T) {
			exact, err := ParseQueryValues(url.Values{"find[" + tt.field + "]": {tt.value}})
			require.NoError(t, err)
			assert.Equal(t, !tt.known, exact.HasUnknownFilter())
			if !tt.known {
				return
			}
			assert.True(t, exact.HasAnyFilters())
			eq, err := ParseQueryValues(url.Values{"find[" + tt.field + "][$eq]": {tt.value}})
			require.NoError(t, err)
			assert.Equal(t, QueryValueToQuery(eq), QueryValueToQuery(exact))
		})
	}
}

// Trio sends each enteredBy it leaves out as find[$and][n][enteredBy][$ne] and iAPS repeats find[enteredBy][$ne],
// encoding them twice; each is one of the $nin
func TestParseEnteredByNotIn(t *testing.T) {
	tests := []struct {
		name  string
		query url.Values
		want  []string
	}{
		{"trio $and", url.Values{"find[$and][0][enteredBy][$ne]": {"Trio"}, "find[$and][1][enteredBy][$ne]": {"iAPS"}}, []string{"Trio", "iAPS"}},
		{"iaps repeated", url.Values{"find[enteredBy][$ne]": {"iAPS", "iAPS%20Watch"}}, []string{"iAPS", "iAPS Watch"}},
		{"with a $nin", url.Values{"find[enteredBy][$ne]": {"Trio"}, "find[enteredBy][$nin]": {"Loop"}}, []string{"Trio", "Loop"}},
		{"none", url.Values{"find[enteredBy]": {"remote"}}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			qv, err := ParseQueryValues(tt.query)
			require.NoError(t, err)
			if tt.want == nil {
				assert.Nil(t, qv.EnteredByNin)
				assert.Equal(t, "remote", qv.EnteredByEq.String())
				return
			}
			require.NotNil(t, qv.EnteredByNin)
			assert.ElementsMatch(t, tt.want, qv.EnteredByNin.ToArray())
			assert.True(t, qv.HasAnyFilters())
		})
	}
}

// Each find[$or] alternative is a query with the others' shared values, and one without is itself
func TestOrBranches(t *testing.T) {
	values := url.Values{
		"find[$or][0][id][$eq]":         {"a"},
		"find[$or][1][dateString][$eq]": {"2026-11-02T12:00:00.000Z"},
		"count":                         {"1"},
	}
	branches := OrBranches(values)
	assert.ElementsMatch(t, []url.Values{
		{"find[id][$eq]": {"a"}, "count": {"1"}},
		{"find[dateString][$eq]": {"2026-11-02T12:00:00.000Z"}, "count": {"1"}},
	}, branches)

	plain := url.Values{"find[id][$eq]": {"a"}}
	assert.Equal(t, []url.Values{plain}, OrBranches(plain))
}

// A search sorted by date reads each document found by its key only when nothing but the date is filtered on
func TestQuery_DatesOnly(t *testing.T) {
	tests := []struct {
		query string
		want  bool
	}{
		{"", true},
		{"sort=date&limit=500", true},
		{"sort=date&date$gt=1778970005948&limit=500&skip=10&fields=date,sgv", true},
		{"sort=created_at&created_at$gt=2026-05-16T22:20:07.238Z&created_at$lte=2026-05-17T22:20:07.238Z", true},
		{"sort=date&date$gt=1778970005948&type=sgv", false},
		{"sort=date&identifier=abc", false},
		{"sort=date&srvCreated$gt=1778970005948", false},
		{"sort=date&eventType=Note", false},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			values, err := url.ParseQuery(tt.query)
			require.NoError(t, err)
			qv, err := ParseQueryValues(values)
			require.NoError(t, err)
			assert.Equal(t, tt.want, QueryValueToQuery(qv).DatesOnly())
		})
	}
}

// Each filter of a query, set alone, makes the query more than its dates, and only what is asked of the documents
// found (their order, page and fields) and the date range do not: a field added to Query is a filter until
// DatesOnly leaves it out
func TestQuery_DatesOnlyOfEachField(t *testing.T) {
	notFilters := []string{"DateGTE", "DateGT", "DateEQ", "DateLTE", "DateLT", "IncludeDeleted", "Limit", "Skip", "CountGiven", "CountAsked",
		"HasFilters", "SortOrder", "Fields", "Envelope"}
	for i := range reflect.TypeFor[Query]().NumField() {
		var q Query
		field := reflect.ValueOf(&q).Elem().Field(i)
		switch field.Kind() {
		case reflect.Pointer:
			field.Set(reflect.New(field.Type().Elem()))
		case reflect.Bool:
			field.SetBool(true)
		case reflect.Int64:
			field.SetInt(1)
		case reflect.Slice:
			field.Set(reflect.MakeSlice(field.Type(), 1, 1))
		default:
			t.Fatalf("%s is a %s, which this test does not set", reflect.TypeFor[Query]().Field(i).Name, field.Kind())
		}
		name := reflect.TypeFor[Query]().Field(i).Name
		assert.Equal(t, slices.Contains(notFilters, name), q.DatesOnly(), name)
	}
}

func BenchmarkQuery_DatesOnly(b *testing.B) {
	sgv := "sgv"
	for name, q := range map[string]Query{"dates": {Limit: 1, CountGiven: true, CountAsked: 1}, "type": {Limit: 288, TypeEq: &sgv}} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				q.DatesOnly()
			}
		})
	}
}
