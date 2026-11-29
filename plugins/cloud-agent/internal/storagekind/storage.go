// Package storagekind names immutable workspace persistence contracts shared by
// the database and runtime adapter. A missing runtime tag means legacy PVC,
// never the current default for newly created workspaces.
package storagekind

import "errors"

const PVC = "cube-pvc-v1"
const RootfsPause = "cube-rootfs-pause-v1"

func Default(agent string) string {
	if agent == "hermes" {
		return RootfsPause
	}
	return PVC
}
func Normalize(agent, kind string) (string, error) {
	if kind == "" {
		kind = Default(agent)
	}
	if kind != PVC && kind != RootfsPause {
		return "", errors.New("unsupported workspace storage kind")
	}
	if kind == RootfsPause && agent != "hermes" {
		return "", errors.New("rootfs Pause storage requires Hermes")
	}
	return kind, nil
}
func Observed(kind string) string {
	if kind == "" {
		return PVC
	}
	return kind
}
