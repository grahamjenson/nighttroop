package db

import (
	"context"
	"fmt"
	"math"
	"time"

	"nighttroop.t1d.nz/data/retention"
	"nighttroop.t1d.nz/data/sql/sitedb"
)

// extendedLookback is the longest a dose's extended part runs, as its column takes
const extendedLookback = 7 * dayMs

// ColdAutomaticDoses are the insulin a loop gave (automatic doses) in the site's packaged days from from up to, not including, to, in ms, the
// newest first, or the oldest, at most limit of them, that keep takes: one for each 5 minutes a loop gave insulin in,
// at their start, with all it gave in them. A day's insulin series has the boluses of a loop and of a person, and its
// events have each dose a person gave, so what the events do not give of a step is the loop's: within is the insulin a
// dose gives from a time until another (sitemodels.InsulinWithin, which this package cannot import). The series is kept to
// 0.001 U, so no less than 0.002 U is a dose. A day whose events are not all kept (dropped), or of the week before
// it, as an extended dose runs that long, has none made: what is a person's is not known. Each has the ID of its
// step, as a made reading has (ColdReadingID).
func ColdAutomaticDoses(ctx context.Context, q *sitedb.Queries, from, to int64, limit int, oldestFirst bool, keep func(at int64) bool, within func(dose *sitedb.InsulinDose, from, to int64) float64) ([]*sitedb.InsulinDose, error) {
	date := func(at int64) string { return time.UnixMilli(at).UTC().Format(time.DateOnly) }
	// The doses a person gave in each day read, by its date, and whether they are all of them
	type people struct {
		doses []*sitedb.InsulinDose
		all   bool
	}
	read := map[string]people{}
	var doses []*sitedb.InsulinDose
	err := eachColdDay(ctx, q, retention.InsulinBolus.Name, from, to, 100, oldestFirst, func() int { return limit - len(doses) }, func(start int64, body []byte) error {
		values, err := retention.UnpackGrid(body)
		if err != nil || len(values) == 0 {
			return fmt.Errorf("not a series: %w", err)
		}
		days, err := q.ColdDaysNewestFirst(ctx, sitedb.ColdDaysNewestFirstParams{Kind: retention.EventsKind, FromDate: date(start - extendedLookback), ToDate: date(start), Limit: extendedLookback/dayMs + 1})
		if err != nil {
			return err
		}
		// The day's own events say what of it a person gave: with none, nothing is known
		known, given := len(days) > 0 && days[0].Date == date(start), []*sitedb.InsulinDose{}
		for _, day := range days {
			of, ok := read[day.Date]
			if !ok {
				_, events, err := retention.ReadEvents(day.Body)
				if err != nil {
					return err
				}
				of.all = events.Dropped == 0
				for _, event := range events.Events {
					if event["k"] == "insulin_doses" {
						dose := &sitedb.InsulinDose{}
						// Basal insulin injected is not in the series of boluses
						if RowOf("insulin_doses", event, dose); dose.IsBasalInsulin == nil || !*dose.IsBasalInsulin {
							of.doses = append(of.doses, dose)
						}
					}
				}
				read[day.Date] = of
			}
			known, given = known && of.all, append(given, of.doses...)
		}
		step := dayMs / int64(len(values))
		for n := range values {
			i := len(values) - 1 - n
			if oldestFirst {
				i = n
			}
			at := start + int64(i)*step
			if !known || len(doses) >= limit || math.IsNaN(values[i]) || at < from || at >= to || !keep(at) {
				continue
			}
			units := values[i]
			for _, dose := range given {
				units -= within(dose, at, at+step)
			}
			if units = math.Round(units*retention.InsulinBolus.Scale) / retention.InsulinBolus.Scale; units >= 0.002 {
				doses = append(doses, &sitedb.InsulinDose{ID: ColdReadingID(at), Dose: units, Automatic: new(true), OccurredAt: at, CreatedAt: at, UpdatedAt: at,
					UtcOffsetMinutes: new(int64(0)), CreatedByIdentityName: "nighttroop", CreatedByDeviceName: new("nighttroop")})
			}
		}
		return nil
	})
	return doses, err
}
