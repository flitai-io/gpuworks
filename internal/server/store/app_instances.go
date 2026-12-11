package store

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/auth"
)

// ErrAppSecretUnavailable: the store has no secretbox to seal or open an
// app instance's gateway key.
var ErrAppSecretUnavailable = errors.New("app gateway keys need the server's secret key")

// AppKeyName names the gateway key of an app instance, so request records
// and usage show which app made a request.
func AppKeyName(instanceName string) string { return "app:" + instanceName }

// appOwnedKeys selects the api_keys rows an app instance reaches the gateway
// with. They are managed with their instance (reset, delete), not as a
// user's keys, and do not count as configured keys (HasAnyAPIKeyContext).
const appOwnedKeys = "id IN (SELECT gateway_key_id FROM app_instances WHERE gateway_key_id > 0)"

func instanceFromRow(r AppInstance) approw.Instance {
	return approw.Instance{
		ID: r.ID, Name: r.Name, App: r.App, NodeID: r.NodeID, StorageID: r.StorageID, VersionID: r.VersionID,
		Desired: r.Desired, Generation: r.Generation, State: r.State, Code: r.Code, Message: r.Message,
		Step: r.Step, Probe: proto.AppProbe{Status: r.ProbeStatus, Error: r.ProbeError},
		EntryPort: r.EntryPort, WebPort: r.WebPort, GatewayPort: r.GatewayPort, GatewayKeyID: r.GatewayKeyID,
		Sandbox: approw.Sandbox{
			Available: r.SandboxAvailable, Reason: r.SandboxReason,
			Containers: r.SandboxContainers, MemoryBytes: r.SandboxMemoryBytes,
		},
		CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC(),
	}
}

func instancesFromRows(rows []AppInstance) []approw.Instance {
	out := make([]approw.Instance, 0, len(rows))
	for _, r := range rows {
		out = append(out, instanceFromRow(r))
	}
	return out
}

type appKey struct {
	row    *APIKey
	cipher string
}

func (s *Store) newAppKey(instanceName string, userID uint) (appKey, error) {
	if s.secretbox == nil {
		return appKey{}, ErrAppSecretUnavailable
	}
	full, prefix := auth.NewAPIKey()
	hash, err := auth.HashPassword(full)
	if err != nil {
		return appKey{}, err
	}
	cipher, err := s.secretbox.Encrypt([]byte(full))
	if err != nil {
		return appKey{}, err
	}
	return appKey{row: &APIKey{TenantID: DefaultTenantID, Name: AppKeyName(instanceName), Prefix: prefix, Hash: hash, UserID: userID}, cipher: cipher}, nil
}

// CreateAppInstance stores a placed instance with a new gateway key in one
// transaction. It starts desired running, generation 1, pending its node's
// first report. The name is checked in the transaction
// (ErrAppInstanceNameTaken), and so is that its app is still installed
// (ErrAppNotInstalled).
func (s *Store) CreateAppInstance(in approw.NewInstance) (approw.Instance, error) {
	key, err := s.newAppKey(in.Name, in.UserID)
	if err != nil {
		return approw.Instance{}, err
	}
	now := time.Now().UTC()
	row := AppInstance{
		ID: in.ID, Name: in.Name, App: in.App, NodeID: in.NodeID, StorageID: in.StorageID,
		Desired: approw.DesiredRunning, Generation: 1, State: approw.StatePending,
		WebPort: in.WebPort, GatewayPort: in.GatewayPort, GatewayKeyCipher: key.cipher,
		CreatedAt: now, UpdatedAt: now,
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var app InstalledApp
		if err := tx.Select("current_version_id").Where("name = ?", in.App).First(&app).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAppNotInstalled
			}
			return err
		}
		row.VersionID = app.CurrentVersionID
		var n int64
		if err := tx.Model(&AppInstance{}).Where("name = ?", in.Name).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return ErrAppInstanceNameTaken
		}
		if err := markTenant(tx, DefaultTenantID).Create(key.row).Error; err != nil {
			return err
		}
		row.GatewayKeyID = key.row.ID
		return tx.Create(&row).Error
	})
	if err != nil {
		return approw.Instance{}, err
	}
	s.apiKeys.changed()
	s.Bus.PublishChange("apikey", key.row.Prefix, "created")
	s.publishApp(row.ID, approw.ChangeCreated)
	return instanceFromRow(row), nil
}

// AppInstanceByName returns the instance with a name (its unique index), or
// approw.ErrNotFound.
func (s *Store) AppInstanceByName(name string) (approw.Instance, error) {
	return s.appInstanceWhere("name = ?", name)
}

// AppInstanceByEntryPort returns the instance an entry port is assigned to
// (the partial unique index on entry_port), or approw.ErrNotFound.
func (s *Store) AppInstanceByEntryPort(port int) (approw.Instance, error) {
	if port <= 0 {
		return approw.Instance{}, errAppRowNotFound
	}
	return s.appInstanceWhere("entry_port > 0 AND entry_port = ?", port)
}

func (s *Store) appInstanceWhere(query string, arg any) (approw.Instance, error) {
	var row AppInstance
	if err := s.reader().Where(query, arg).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return approw.Instance{}, errAppRowNotFound
		}
		return approw.Instance{}, err
	}
	return instanceFromRow(row), nil
}

// AssignAppEntryPort gives instance id the first port of pool that no other
// instance holds, in one transaction, unless it already holds a port of
// pool; it returns the instance's port, 0 when every port of pool is taken
// (the instance then keeps none). The ports in use are one read of the
// partial index on entry_port, and the unique index there refuses a port two
// writers both chose.
func (s *Store) AssignAppEntryPort(id string, pool []int) (int, error) {
	var port int
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var row AppInstance
		if err := tx.Select("id", "entry_port").Where("id = ?", id).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errAppRowNotFound
			}
			return err
		}
		if slices.Contains(pool, row.EntryPort) {
			port = row.EntryPort
			return nil
		}
		// Workspace ports share the pool (ADR 0150).
		used, err := entryPortsInUse(tx)
		if err != nil {
			return err
		}
		for _, p := range pool {
			if p > 0 && !used[p] {
				port = p
				break
			}
		}
		return tx.Model(&AppInstance{}).Where("id = ?", id).Updates(map[string]any{"entry_port": port, "updated_at": time.Now().UTC()}).Error
	})
	if err != nil {
		return 0, err
	}
	s.publishApp(id, approw.ChangeEntry)
	return port, nil
}

// AppInstanceByID returns one instance, or ErrNotFound.
func (s *Store) AppInstanceByID(id string) (approw.Instance, error) {
	return s.appInstanceWhere("id = ?", id)
}

// ListAppInstances returns every instance, oldest first, in the order of
// idx_app_instances_created. Only the management list reads the whole table;
// nothing per node or per event does.
func (s *Store) ListAppInstances() ([]approw.Instance, error) {
	var rows []AppInstance
	if err := s.reader().Order("created_at, id").Find(&rows).Error; err != nil {
		return nil, err
	}
	return instancesFromRows(rows), nil
}

// AppInstancesForNode returns the instances placed on one node, stopped ones
// too, in ID order (idx_app_instances_node): what the node's desired state,
// its port allocation and its offline handling read.
func (s *Store) AppInstancesForNode(nodeID uint) ([]approw.Instance, error) {
	var rows []AppInstance
	if err := s.db.Where("node_id = ?", nodeID).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	return instancesFromRows(rows), nil
}

// TakenAppInstanceNames returns which of names are taken (the unique index
// on name).
func (s *Store) TakenAppInstanceNames(names []string) (map[string]bool, error) {
	var taken []string
	if err := s.reader().Model(&AppInstance{}).Where("name IN ?", names).Pluck("name", &taken).Error; err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(taken))
	for _, n := range taken {
		out[n] = true
	}
	return out, nil
}

// AppInstanceCountsByNode counts the instances on each node that has any:
// placement prefers the emptier node. One grouped read, on create only.
func (s *Store) AppInstanceCountsByNode() (map[uint]int, error) {
	var rows []struct {
		NodeID uint
		N      int
	}
	if err := s.reader().Model(&AppInstance{}).Select("node_id, count(*) AS n").Group("node_id").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[uint]int, len(rows))
	for _, r := range rows {
		out[r.NodeID] = r.N
	}
	return out, nil
}

// SetAppDesired records whether the instance should run. restart also asks
// for a new container (generation + 1) and implies running; starting a
// stopped instance is a new generation too, so whatever was bound to the old
// container ends with it. A new generation is pending until its node reports
// it (an offline node stays offline).
func (s *Store) SetAppDesired(id string, running, restart bool) error {
	now := time.Now().UTC()
	updates := map[string]any{"desired": approw.DesiredStopped, "updated_at": now}
	switch {
	case restart:
		updates = newGeneration(now)
		updates["desired"] = approw.DesiredRunning
	case running:
		stopped := approw.DesiredStopped
		updates["desired"] = approw.DesiredRunning
		updates["generation"] = gorm.Expr("CASE WHEN desired = ? THEN generation + 1 ELSE generation END", stopped)
		updates["state"] = gorm.Expr("CASE WHEN desired = ? AND state <> ? THEN ? ELSE state END", stopped, approw.StateNodeOffline, approw.StatePending)
		updates["code"] = gorm.Expr("CASE WHEN desired = ? THEN '' ELSE code END", stopped)
		updates["message"] = gorm.Expr("CASE WHEN desired = ? THEN '' ELSE message END", stopped)
		updates["step"] = gorm.Expr("CASE WHEN desired = ? THEN '' ELSE step END", stopped)
		updates["probe_status"] = gorm.Expr("CASE WHEN desired = ? THEN 0 ELSE probe_status END", stopped)
		updates["probe_error"] = gorm.Expr("CASE WHEN desired = ? THEN '' ELSE probe_error END", stopped)
	}
	res := s.db.Model(&AppInstance{}).Where("id = ?", id).Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errAppRowNotFound
	}
	s.publishApp(id, approw.ChangeDesired)
	return nil
}

// SetAppServerState records a state the server decides for one instance (a
// failure it found before the node could try, with its code and message;
// the node's step and probe no longer apply). It writes only a change and
// reports whether it wrote.
func (s *Store) SetAppServerState(id, state, code, message string) (bool, error) {
	code, message = truncate(code, appCodeMax), truncate(message, appMessageMax)
	res := s.db.Model(&AppInstance{}).
		Where("id = ? AND NOT (state = ? AND code = ? AND message = ? AND step = '' AND probe_status = 0 AND probe_error = '')", id, state, code, message).
		Updates(map[string]any{"state": state, "code": code, "message": message, "step": "", "probe_status": 0, "probe_error": "", "updated_at": time.Now().UTC()})
	if res.Error != nil || res.RowsAffected == 0 {
		return false, res.Error
	}
	s.publishApp(id, approw.ChangeState)
	return true, nil
}

// SetNodeAppsState moves the node's instances whose state is one of from to
// state (clearing their failure), in one indexed write, and returns the ones
// it moved. Node offline: every state but node_offline; back: node_offline
// to pending.
func (s *Store) SetNodeAppsState(nodeID uint, from []string, exclude bool, state string) ([]string, error) {
	var moved []string
	err := s.db.Transaction(func(tx *gorm.DB) error {
		q := tx.Model(&AppInstance{}).Where("node_id = ?", nodeID)
		if exclude {
			q = q.Where("state NOT IN ?", from)
		} else {
			q = q.Where("state IN ?", from)
		}
		if err := q.Order("id").Pluck("id", &moved).Error; err != nil {
			return err
		}
		if len(moved) == 0 {
			return nil
		}
		updates := map[string]any{"state": state, "updated_at": time.Now().UTC()}
		clearObservation(updates)
		return tx.Model(&AppInstance{}).Where("id IN ?", moved).Updates(updates).Error
	})
	if err != nil {
		return nil, err
	}
	for _, id := range moved {
		s.publishApp(id, approw.ChangeState)
	}
	return moved, nil
}

// ResetAppGatewayKey replaces an instance's gateway key: the old one is
// revoked at once (its row stays, so the usage it has keeps its name), and
// the container is recreated (a new generation) with the new one.
func (s *Store) ResetAppGatewayKey(id string, userID uint) error {
	inst, err := s.AppInstanceByID(id)
	if err != nil {
		return err
	}
	key, err := s.newAppKey(inst.Name, userID)
	if err != nil {
		return err
	}
	var oldPrefix string
	now := time.Now().UTC()
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var row AppInstance
		if err := tx.Where("id = ?", id).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errAppRowNotFound
			}
			return err
		}
		prefix, err := revokeAppKey(tx, row.GatewayKeyID, now)
		if err != nil {
			return err
		}
		oldPrefix = prefix
		if err := markTenant(tx, DefaultTenantID).Create(key.row).Error; err != nil {
			return err
		}
		updates := newGeneration(now)
		updates["gateway_key_id"], updates["gateway_key_cipher"] = key.row.ID, key.cipher
		return tx.Model(&AppInstance{}).Where("id = ?", id).Updates(updates).Error
	})
	if err != nil {
		return err
	}
	s.forgetAppKey(oldPrefix)
	s.apiKeys.changed()
	s.Bus.PublishChange("apikey", key.row.Prefix, "created")
	s.publishApp(id, approw.ChangeKey)
	return nil
}

// revokeAppKey revokes the key row keyID and returns its prefix ("" for no
// row). App instances' gateway keys are the default tenant's: apps are
// platform data an administrator of that tenant manages (ADR 0094 decision
// 9), and a key belongs to a tenant.
func revokeAppKey(tx *gorm.DB, keyID uint, now time.Time) (string, error) {
	if keyID == 0 {
		return "", nil
	}
	var old APIKey
	err := tenantAPIKeys(tx, DefaultTenantID).Select("id", "prefix").Where("id = ?", keyID).First(&old).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if err := tenantAPIKeys(tx, DefaultTenantID).Where("id = ? AND revoked_at IS NULL", keyID).Update("revoked_at", now).Error; err != nil {
		return "", err
	}
	return old.Prefix, nil
}

func (s *Store) forgetAppKey(prefix string) {
	if prefix == "" {
		return
	}
	s.apiKeys.forget(prefix)
	s.Bus.PublishChange("apikey", prefix, "revoked")
}

// DeleteAppInstance removes an instance and revokes its gateway key in one
// transaction, returning the removed row (its node), with its ended job runs
// (DeleteAppInstanceWithRuns); an instance with a run that has not ended is
// kept. The data directories on the storage are left alone.
func (s *Store) DeleteAppInstance(id string) (approw.Instance, error) {
	inst, _, err := s.DeleteAppInstanceWithRuns(id)
	return inst, err
}

// AppGatewayKey opens an instance's gateway key.
func (s *Store) AppGatewayKey(id string) (string, error) {
	if s.secretbox == nil {
		return "", ErrAppSecretUnavailable
	}
	var row AppInstance
	if err := s.reader().Select("id", "gateway_key_cipher").Where("id = ?", id).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", errAppRowNotFound
		}
		return "", err
	}
	if row.GatewayKeyCipher == "" {
		return "", fmt.Errorf("app instance %s has no gateway key", id)
	}
	raw, err := s.secretbox.Decrypt(row.GatewayKeyCipher)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// APIKeyPrefixByID returns the clear prefix of a key, for display.
func (s *Store) APIKeyPrefixByID(id uint) (string, error) {
	var key APIKey
	if err := tenantAPIKeys(s.reader(), DefaultTenantID).Select("prefix").Where("id = ?", id).First(&key).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", errAppRowNotFound
		}
		return "", err
	}
	return key.Prefix, nil
}
