package nvgui

import "testing"

func TestOptionsCarryPreferredHours(t *testing.T) {
	app := newTestApp(t)
	app.busyStart.Set(9)
	app.busyEnd.Set(18)
	app.busyDaysAgo.Set(2)

	o := app.options()
	if o.BusyStart != 9 || o.BusyEnd != 18 || o.BusyDaysAgo != 2 {
		t.Fatalf("preferred hours = %d-%d, daysAgo=%d; want 9-18 / 2",
			o.BusyStart, o.BusyEnd, o.BusyDaysAgo)
	}
}
