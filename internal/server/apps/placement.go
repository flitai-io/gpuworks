package apps

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// instanceNameRE is an instance name: what an app name may be, so the
// default (the app's own name) always is one.
var instanceNameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

// ValidInstanceName reports whether name may name an instance.
func ValidInstanceName(name string) bool { return instanceNameRE.MatchString(name) }

// nameCandidates is how many default names one read tries.
const nameCandidates = 32

// newInstanceID returns a fresh instance ID: "app-" and 12 random hex digits.
func newInstanceID() (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "app-" + hex.EncodeToString(b[:]), nil
}

// instanceName is the name a new instance gets: the one asked for, which
// must be free, or the app's name, then "<app>-2", "-3"... while taken.
func (s *Service) instanceName(app, asked string) (string, error) {
	if asked != "" {
		if !ValidInstanceName(asked) {
			return "", messages.NewProductError(messages.ErrorAppInstanceNameInvalid,
				strconv.Quote(asked)+" is not an instance name (a lowercase letter, then up to 39 lowercase letters, digits or hyphens)",
				map[string]any{"name": asked})
		}
		taken, err := s.store.TakenAppInstanceNames([]string{asked})
		if err != nil {
			return "", err
		}
		if taken[asked] {
			return "", nameTaken(asked)
		}
		return asked, nil
	}
	for from := 1; ; from += nameCandidates {
		var names []string
		for n := from; n < from+nameCandidates; n++ {
			name := app
			if n > 1 {
				suffix := "-" + strconv.Itoa(n)
				name = app[:min(len(app), 40-len(suffix))] + suffix
			}
			names = append(names, name)
		}
		taken, err := s.store.TakenAppInstanceNames(names)
		if err != nil {
			return "", err
		}
		for _, name := range names {
			if !taken[name] {
				return name, nil
			}
		}
	}
}

func nameTaken(name string) error {
	return messages.NewProductError(messages.ErrorAppInstanceNameTaken, "another app instance is named "+name, map[string]any{"name": name})
}

// Reasons a named node cannot take an instance (APP_NODE_UNSUPPORTED).
const (
	nodeMissing = "missing"
	nodeOffline = "offline"
	nodeNoApps  = "agent"
	nodeStorage = "storage"
)

// checkStorage checks the storage an instance would keep its data on: an
// app that keeps data needs an enabled storage, shared unless the app
// allows a local one; an app that keeps none takes none.
func (s *Service) checkStorage(app string, spec *appspec.Spec, storageID uint) error {
	unavailable := func(storage any, reason string) error {
		return messages.NewProductError(messages.ErrorAppStorageUnavailable,
			fmt.Sprintf("storage %v cannot hold app %s's data (%s)", storage, app, reason),
			map[string]any{"storage": storage, "reason": reason, "app": app})
	}
	if spec.Data == nil {
		if storageID != 0 {
			return unavailable(storageID, "unused")
		}
		return nil
	}
	if storageID == 0 {
		return unavailable(0, "required")
	}
	storage, err := s.store.AppStorage(storageID)
	if errors.Is(err, approw.ErrNotFound) {
		return unavailable(storageID, "missing")
	}
	if err != nil {
		return err
	}
	if reason := storageReason(spec, storage); reason != "" {
		return unavailable(storage.Name, reason)
	}
	return nil
}

// Reasons a storage cannot hold an app's data (APP_STORAGE_UNAVAILABLE,
// dto.AppPlacementStorage.Reason).
const (
	storageDisabled = "disabled"
	storageLocal    = "local"
)

// storageReason is why storage cannot hold the data of an app that keeps
// data ("" when it can): it is disabled, or local while the app wants a
// shared one.
func storageReason(spec *appspec.Spec, storage approw.Storage) string {
	switch {
	case !storage.Enabled:
		return storageDisabled
	case !proto.StorageShared(storage.Type) && !allowsLocal(spec):
		return storageLocal
	}
	return ""
}

// nodeReason is why node cannot take an instance whose data is on storage
// storageID ("" when it can): it is offline, its agent runs no apps, or the
// storage is not ready and writable there (storageNodes are the nodes
// where it is; storageID 0 keeps no data).
func (s *Service) nodeReason(node approw.Node, storageID uint, storageNodes []approw.Node) string {
	switch {
	case !s.nodes.Online(node.UUID):
		return nodeOffline
	case !hasCap(s.nodes.NodeCaps(node.UUID), proto.CapApps):
		return nodeNoApps
	case storageID != 0 && !containsNode(storageNodes, node.ID):
		return nodeStorage
	}
	return ""
}

// candidates are the nodes that can take the instance, best first: online,
// their agent running apps, the storage ready and writable there; fewer
// instances first, then the older node. A named node is the only candidate,
// or refused with the reason.
func (s *Service) candidates(nodeUUID string, storageID uint) ([]approw.Node, error) {
	var nodes []approw.Node
	var err error
	if storageID != 0 {
		nodes, err = s.store.AppStorageNodes(storageID)
	} else if nodeUUID == "" {
		nodes, err = s.store.OnlineAppNodes()
	}
	if err != nil {
		return nil, err
	}
	if nodeUUID != "" {
		return s.namedNode(nodeUUID, storageID, nodes)
	}
	var out []approw.Node
	for _, node := range nodes {
		if s.nodeReason(node, storageID, nodes) == "" {
			out = append(out, node)
		}
	}
	if len(out) == 0 {
		return nil, messages.NewProductError(messages.ErrorAppNoEligibleNode, "no online node that runs apps can hold the instance",
			map[string]any{"storage": storageID})
	}
	load, err := s.store.AppInstanceCountsByNode()
	if err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if load[out[i].ID] != load[out[j].ID] {
			return load[out[i].ID] < load[out[j].ID]
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (s *Service) namedNode(nodeUUID string, storageID uint, storageNodes []approw.Node) ([]approw.Node, error) {
	unsupported := func(name, reason string) error {
		return messages.NewProductError(messages.ErrorAppNodeUnsupported, "node "+name+" cannot run the instance ("+reason+")",
			map[string]any{"node": name, "reason": reason})
	}
	node, err := s.store.AppNodeByUUID(nodeUUID)
	if errors.Is(err, approw.ErrNotFound) {
		return nil, unsupported(nodeUUID, nodeMissing)
	}
	if err != nil {
		return nil, err
	}
	if reason := s.nodeReason(node, storageID, storageNodes); reason != "" {
		return nil, unsupported(node.Name, reason)
	}
	return []approw.Node{node}, nil
}

func containsNode(nodes []approw.Node, id uint) bool {
	for _, n := range nodes {
		if n.ID == id {
			return true
		}
	}
	return false
}

// residentPorts says which ports of its node an instance of an app whose
// resident service is res holds: a web port when the service serves a web
// interface, the node-local endpoint port when it reaches deployed models or
// calls other apps (one endpoint serves both). An app with only jobs (res
// nil) holds none.
func residentPorts(res *appspec.Service) (web, endpoint bool) {
	if res == nil {
		return false, false
	}
	return res.Web != nil, res.Gateway || res.Calls || res.PlatformJobs()
}

// allocatePorts picks the ports an instance on node needs (web, endpoint),
// none that another instance or a job run's master port there holds, nor
// one in avoid (ports this pass already handed out); 0 for a port it does
// not need. Creating an instance and re-importing its app both take their
// ports from here, with s.placeMu held.
func (s *Service) allocatePorts(node approw.Node, web, endpoint bool, avoid map[int]bool) (webPort, endpointPort int, err error) {
	count := 0
	if web {
		count++
	}
	if endpoint {
		count++
	}
	ports, err := s.pickPorts(node, count, avoid)
	if err != nil {
		return 0, 0, err
	}
	if web {
		webPort, ports = ports[0], ports[1:]
	}
	if endpoint {
		endpointPort = ports[0]
	}
	return webPort, endpointPort, nil
}

// pickPorts gives an instance count ports on node from the apps' range,
// none another instance or a job run's master port there holds, nor one in
// avoid.
func (s *Service) pickPorts(node approw.Node, count int, avoid map[int]bool) ([]int, error) {
	if count == 0 {
		return nil, nil
	}
	used, err := s.usedPorts(node.ID)
	if err != nil {
		return nil, err
	}
	var out []int
	for port := s.ports.Start; port <= s.ports.End && len(out) < count; port++ {
		if !used[port] && !avoid[port] {
			out = append(out, port)
		}
	}
	if len(out) < count {
		return nil, messages.NewProductError(messages.ErrorAppPortsExhausted, "node "+node.Name+" has no free ports for the instance",
			map[string]any{"node": node.Name, "start": s.ports.Start, "end": s.ports.End})
	}
	return out, nil
}
