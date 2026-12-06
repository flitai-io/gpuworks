package store

import "gorm.io/gorm"

func addNodeAgentInstallationID(db *gorm.DB) error {
	m := db.Migrator()
	if !m.HasTable(&Node{}) {
		return nil
	}
	if !m.HasColumn(&Node{}, "AgentInstallationID") {
		if err := m.AddColumn(&Node{}, "AgentInstallationID"); err != nil {
			return err
		}
	}
	if !m.HasIndex(&Node{}, "AgentInstallationID") {
		return m.CreateIndex(&Node{}, "AgentInstallationID")
	}
	return nil
}

func (s *Store) SetNodeAgentInstallationID(uuid, id string) error {
	return s.db.Model(&Node{}).Where("uuid = ? AND agent_installation_id <> ?", uuid, id).
		UpdateColumn("agent_installation_id", id).Error
}

// NodeAgentInstallationOwners needs at most two matches to detect a copied ID.
func (s *Store) NodeAgentInstallationOwners(id string) ([]string, error) {
	var owners []string
	err := s.db.Model(&Node{}).Where("agent_installation_id = ?", id).Limit(2).Pluck("uuid", &owners).Error
	return owners, err
}
