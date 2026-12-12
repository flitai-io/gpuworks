package store

import "gorm.io/gorm"

// addRoutingControls adds the gateway routing columns: the routing rules a
// deployment sets for itself (DeploymentRoutingRules) and an administrator's
// routing control of each replica (Instance.RoutePaused,
// Instance.RouteMaxInflight). Existing rows follow the platform's rules and
// route as before.
func addRoutingControls(db *gorm.DB) error {
	if db.Migrator().HasTable(&Deployment{}) {
		for _, column := range deploymentRoutingColumns {
			if db.Migrator().HasColumn(&Deployment{}, column) {
				continue
			}
			if err := db.Migrator().AddColumn(&Deployment{}, column); err != nil {
				return err
			}
		}
	}
	if !db.Migrator().HasTable(&Instance{}) {
		return nil
	}
	for _, field := range []string{"RoutePaused", "RouteMaxInflight"} {
		if db.Migrator().HasColumn(&Instance{}, field) {
			continue
		}
		if err := db.Migrator().AddColumn(&Instance{}, field); err != nil {
			return err
		}
	}
	return nil
}
