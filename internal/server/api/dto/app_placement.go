package dto

// AppPlacement is what the dialog that creates an instance of an app needs,
// computed by the server with the rules it applies at create time
// (GET /app-catalog/{name}/placement?storage_id=N): the storages that could
// hold the app's data ([] for an app that keeps none), each with whether it
// can and why not, and the nodes that could take the instance with its
// data on storage storage_id, each with whether it can and why not. For an
// app that keeps data and no storage_id, Nodes is [] (choose a storage
// first).
type AppPlacement struct {
	Storages []AppPlacementStorage `json:"storages"`
	Nodes    []AppPlacementNode    `json:"nodes"`
}

// AppPlacementStorage is one storage. Reason, when it cannot hold the
// app's data, is "disabled" or "local" (a local storage, and the app wants
// a shared one); "" when it can. Default is the storage new work goes to.
type AppPlacementStorage struct {
	ID       uint   `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Default  bool   `json:"default"`
	Eligible bool   `json:"eligible"`
	Reason   string `json:"reason"`
}

// AppPlacementNode is one node: the online nodes and those where the
// chosen storage is ready. Reason, when it cannot take the instance, is
// "offline", "agent" (its agent runs no apps) or "storage" (the storage is
// not ready and writable there); "" when it can.
type AppPlacementNode struct {
	NodeUUID string `json:"node_uuid"`
	NodeName string `json:"node_name"`
	Eligible bool   `json:"eligible"`
	Reason   string `json:"reason"`
}
