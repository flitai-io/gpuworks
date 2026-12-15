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
			if err := orderYieldInstancesSleep(tx, order.DeploymentID, order.Instances, order.Level, order.Mode, order.Held); err != nil {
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

// orderYieldInstancesSleep is a yield group's write in tx. Unlike an ordinary
// instance or deployment-wide sleep, every named recipient must still hold a
// sleep intent: a yield that races a replica leaving cannot put the other
// holders to sleep and leave this one awake.
func orderYieldInstancesSleep(tx *gorm.DB, depID uint, uuids []string, level int, mode string, held bool) error {
	var insts []Instance
	if err := acrossTenants(tx).db.Where("deployment_id = ? AND uuid IN ?", depID, uuids).Find(&insts).Error; err != nil {
		return err
	}
	byUUID := make(map[string]Instance, len(insts))
	for i := range insts {
		byUUID[insts[i].UUID] = insts[i]
	}
	ordered := make([]Instance, 0, len(uuids))
	for _, uuid := range uuids {
		in, ok := byUUID[uuid]
		if !ok || !HoldsSleepIntent(&in) {
			return ErrNotFound
		}
		ordered = append(ordered, in)
	}
	return writeSleepIntent(tx, ordered, level, mode, held)
}
