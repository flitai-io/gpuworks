package store

import "gorm.io/gorm"

// appInstanceProbeColumns are the columns addAppInstanceProbe adds to
// app_instances: what a starting instance is doing and what its health
// probe last saw. Every existing row gets the defaults (no step, nothing
// seen): the next report of its node fills them in.
var appInstanceProbeColumns = []string{"Step", "ProbeStatus", "ProbeError"}

// addAppInstanceProbe adds the step and probe columns to app_instances. It
// runs again on the shape it made without changing it.
func addAppInstanceProbe(db *gorm.DB) error {
	if !db.Migrator().HasTable(&AppInstance{}) {
		return nil
	}
	for _, field := range appInstanceProbeColumns {
		if db.Migrator().HasColumn(&AppInstance{}, field) {
			continue
		}
		if err := db.Migrator().AddColumn(&AppInstance{}, field); err != nil {
			return err
		}
	}
	return nil
}
