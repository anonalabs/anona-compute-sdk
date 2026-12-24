package cli

import "time"

// A projected month bill is not shown until the first projectionHoldDays full
// UTC days of the month are over: before that it multiplies a few hours of use
// out to a month and reads as a bill. The dashboard holds it the same way.
// Only the human output holds it; --json and MCP keep the API's value.
const projectionHoldDays = 3

// projectionShown reports whether a projection may be shown at asOf, the usage
// report's own time: from 00:00:00Z on day projectionHoldDays+1 of its UTC month.
func projectionShown(asOf time.Time) bool {
	u := asOf.UTC()
	from := time.Date(u.Year(), u.Month(), projectionHoldDays+1, 0, 0, 0, 0, time.UTC)
	return !u.Before(from)
}
