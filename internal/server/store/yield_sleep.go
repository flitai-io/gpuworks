package store

import "gorm.io/gorm"

// YieldSleep is a sleep order on the instances of one occupant. A yielding
// wake requires all of its occupants to give way.
type YieldSleep struct {
	DeploymentID uint
	Instances    []string
	Level        int
	Mode         string
	Held         bool
}

// OrderYieldSleeps writes the sleep orders of one yielding wake atomically.
// On refusal it returns the index of the occupant that could not sleep.
func (s *Store) OrderYieldSleeps(orders []YieldSleep) (int, error) {
	index := 0
	err := s.db.Transaction(func(tx *gorm.DB) error {
		for i, order := range orders {
			index = i
			if err := orderInstancesSleep(tx, order.DeploymentID, order.Instances, order.Level, order.Mode, order.Held); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return index, err
	}
	for _, order := range orders {
		s.publishInstancesSleep(order.DeploymentID, order.Instances)
	}
	return 0, nil
}
