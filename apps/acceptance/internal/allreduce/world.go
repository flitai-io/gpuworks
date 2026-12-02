package allreduce

import (
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
)

// The rank contract: how a run spread over several nodes tells each node's
// job who it is. The names mirror what the platform's multi-node inference
// passes to each node; they are read from the environment, not declared as
// job parameters, because the platform sets them, not the person filling
// the job's form. ncclWorldEnv is the one place they are translated.
const (
	envNNodes     = "NNODES"      // number of nodes (processes) in the run; unset or 1: one node
	envNodeRank   = "NODE_RANK"   // this node's rank, 0-based
	envMasterAddr = "MASTER_ADDR" // address of rank 0, reachable from every node
	envMasterPort = "MASTER_PORT" // rendezvous port rank 0 listens on
)

// maxNodes bounds NNODES; past it the value is a mistake.
const maxNodes = 4096

// World is one process's place in the run: Size processes, one per node,
// each owning every GPU visible on its node.
type World struct {
	Size       int    `json:"size"`
	Rank       int    `json:"rank"`
	MasterAddr string `json:"master_addr,omitempty"`
	MasterPort int    `json:"master_port,omitempty"`
}

// MultiNode reports whether the run spans more than one process.
func (w World) MultiNode() bool { return w.Size > 1 }

var hostPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

// readWorld reads the rank contract. Without NNODES (or with NNODES=1) the
// run is one node and the other variables must not say otherwise.
func readWorld(lookup func(string) (string, bool)) (World, error) {
	get := func(name string) string {
		v, _ := lookup(name)
		return strings.TrimSpace(v)
	}
	w := World{Size: 1}
	if v := get(envNNodes); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxNodes {
			return w, fmt.Errorf("%s=%q: want a whole number from 1 to %d", envNNodes, v, maxNodes)
		}
		w.Size = n
	}
	if v := get(envNodeRank); v != "" {
		r, err := strconv.Atoi(v)
		if err != nil || r < 0 || r >= w.Size {
			return w, fmt.Errorf("%s=%q: want a whole number from 0 to %s-1 (%d)", envNodeRank, v, envNNodes, w.Size-1)
		}
		w.Rank = r
	}
	if !w.MultiNode() {
		return w, nil
	}
	addr := strings.TrimSuffix(strings.TrimPrefix(get(envMasterAddr), "["), "]")
	if net.ParseIP(addr) == nil && !hostPattern.MatchString(addr) {
		return w, fmt.Errorf("%s=%q: a run over %d nodes needs rank 0's IP address or host name", envMasterAddr, get(envMasterAddr), w.Size)
	}
	w.MasterAddr = addr
	port, err := strconv.Atoi(get(envMasterPort))
	if err != nil || port < 1 || port > 65535 {
		return w, fmt.Errorf("%s=%q: a run over %d nodes needs a port from 1 to 65535", envMasterPort, get(envMasterPort), w.Size)
	}
	w.MasterPort = port
	return w, nil
}

// ncclTestsRankVars are every variable nccl-tests (built without MPI) reads
// to place a process in a multi-process run; see ncclWorldEnv.
var ncclTestsRankVars = []string{
	"NCCL_COMM_ID",
	"NCCL_TESTS_COMM_NRANKS", "NCCL_TESTS_COMM_RANK", "NCCL_TESTS_COMM_LOCAL_RANK",
	"NCCL_TESTS_DEVICE", "NCCL_TESTS_SPLIT", "NCCL_TESTS_SPLIT_MASK",
}

// ncclWorldEnv translates the rank contract into what nccl-tests 2.22.0
// built without MPI reads (src/control_env.h, README "Multi-process without
// MPI"):
//
//   - NCCL_COMM_ID=<host>:<port>, identical on every process: NCCL's own
//     bootstrap, whose root rank 0 opens on that address.
//   - NCCL_TESTS_COMM_NRANKS and NCCL_TESTS_COMM_RANK: the process count and
//     this process's rank. They take precedence over launcher variables
//     (RANK/WORLD_SIZE, SLURM_*, ...) that a container might also carry.
//   - NCCL_TESTS_COMM_LOCAL_RANK=0: one process per node owns all the
//     node's visible GPUs, so its first GPU is device 0 (nccl-tests picks
//     device localRank*nThreads*nGpus + i).
//
// The total NCCL rank count is processes x GPUs per process, so every node
// must see the same number of GPUs (-g, set by the caller). A one-node run
// sets none of these and removes any the environment carries, so a stray
// NCCL_COMM_ID cannot turn it into a multi-process run.
func ncclWorldEnv(w World) (set []string, drop []string) {
	if !w.MultiNode() {
		return nil, ncclTestsRankVars
	}
	return []string{
		"NCCL_COMM_ID=" + net.JoinHostPort(w.MasterAddr, strconv.Itoa(w.MasterPort)),
		"NCCL_TESTS_COMM_NRANKS=" + strconv.Itoa(w.Size),
		"NCCL_TESTS_COMM_RANK=" + strconv.Itoa(w.Rank),
		"NCCL_TESTS_COMM_LOCAL_RANK=0",
	}, ncclTestsRankVars
}
