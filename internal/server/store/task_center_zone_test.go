package store

import (
	"reflect"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/tasks/taskrow"
)

// Every writer stores its times in UTC (GORM's NowFunc, time.Now().UTC()),
// and SQLite compares them as text, so a bound must be written in UTC too
// whatever the zone of the server: a row an hour older than Since is out,
// one an hour newer is in, and two rows of the same instant are told apart
// by their IDs. The bound of each owner is the zone its taskCols names.
func TestTaskWindowBoundsCompareInTheZoneWritersStoreTimes(t *testing.T) {
	for _, o := range tcOwners() {
		t.Run(o.name, func(t *testing.T) {
			st := newTestStore(t)
			base := tcBase()
			since := base.Add(-48 * time.Hour)
			o.insert(t, st, tcRow{n: 1, state: o.ended[0], at: since.Add(-time.Hour)})
			o.insert(t, st, tcRow{n: 2, state: o.ended[0], at: since.Add(time.Hour)})
			o.insert(t, st, tcRow{n: 3, state: o.ended[0], at: since.Add(time.Hour)})
			w := taskrow.Window{EndedStates: o.ended, Since: since}
			if got, want := tcRead(t, o, st, w), tcWant(o, 3, 2); !reflect.DeepEqual(got, want) {
				t.Errorf("Since 48h ago in zone %v: got %v, want %v (an hour either side of the bound)", time.Local, got, want)
			}
			w.Mode, w.At, w.ID = taskrow.BoundTuple, since.Add(time.Hour), o.id(3)
			if got, want := tcRead(t, o, st, w), tcWant(o, 2); !reflect.DeepEqual(got, want) {
				t.Errorf("tuple cursor at the same instant in zone %v: got %v, want %v", time.Local, got, want)
			}
		})
	}
}
