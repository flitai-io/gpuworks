package appspec

import (
	"strconv"
	"strings"
)

// Rank variables: the second class of variables the platform supplies, to a
// job that spans several nodes (x-gpuworks.job.nodes.max above 1). They are
// the names the inference launch uses, so a launcher written for one runs
// under the other. Every reference carries a default (${NNODES:-1}), which is
// what plain `docker compose run` uses: a one-node run whose rank 0 is the
// node itself.
const (
	VarNNodes     = "NNODES"      // the number of nodes in the run; default 1
	VarNodeRank   = "NODE_RANK"   // this node's rank, 0-based; default 0
	VarNodeAddr   = "NODE_ADDR"   // this node's address on the network the ranks share
	VarMasterAddr = "MASTER_ADDR" // rank 0's address on that network
	VarMasterPort = "MASTER_PORT" // a port reserved on rank 0's node for the run
)

// RankVariables lists the rank variables in a stable order.
var RankVariables = []string{VarNNodes, VarNodeRank, VarNodeAddr, VarMasterAddr, VarMasterPort}

// rankDefaults are the defaults two of the variables must carry, so that
// plain compose runs one node.
var rankDefaults = map[string]string{VarNNodes: "1", VarNodeRank: "0"}

// RankValues are the values of the rank variables for one rank of one run.
type RankValues struct {
	NNodes     int
	NodeRank   int
	NodeAddr   string
	MasterAddr string
	MasterPort int
}

func isRankVariable(name string) bool {
	for _, v := range RankVariables {
		if v == name {
			return true
		}
	}
	return false
}

// lookup returns the value of a rank variable; empty means unset, so the
// reference's written default applies.
func (r RankValues) lookup(name string) string {
	positive := func(n int) string {
		if n <= 0 {
			return ""
		}
		return strconv.Itoa(n)
	}
	switch name {
	case VarNNodes:
		return positive(r.NNodes)
	case VarNodeRank:
		if r.NodeRank < 0 {
			return ""
		}
		return strconv.Itoa(r.NodeRank)
	case VarNodeAddr:
		return r.NodeAddr
	case VarMasterAddr:
		return r.MasterAddr
	case VarMasterPort:
		return positive(r.MasterPort)
	}
	return ""
}

// checkRankReference checks one reference to a rank variable: only a job
// that spans several nodes is given them, and every reference carries the
// default that makes plain compose a one-node run.
func (p *parser) checkRankReference(d *serviceDraft, r reference) {
	name := r.seg.name
	switch {
	case r.field == fieldVolume:
		return // the volume's source is refused as a whole
	case d.job && !d.params, d.nodesBad:
		return // the job's declaration did not read; its node range is unknown
	case !d.job || !d.svc.Job.MultiNode():
		p.add(r.node, r.path, CodeRankVariableSingleNode,
			"${"+name+"}: rank variables are given to a job that spans several nodes only; declare x-gpuworks.job.nodes with max above 1, or remove the reference",
			"variable", name, "service", d.svc.Name)
		return
	}
	if !r.seg.hasDefault {
		p.add(r.node, r.path, CodePlatformDefaultMissing,
			"${"+name+"} needs a default, as in ${"+name+":-...}, so plain `docker compose run` runs the file", "variable", name)
		return
	}
	if want, ok := rankDefaults[name]; ok && r.seg.def != want {
		p.add(r.node, r.path, CodeRankDefault,
			"${"+name+"} must default to "+strconv.Quote(want)+" so that plain compose runs one node, not "+strconv.Quote(r.seg.def),
			"variable", name, "want", want, "written", r.seg.def)
	}
	if r.stringForm && strings.ContainsAny(r.seg.def, " \t\n\r'\"\\") {
		p.add(r.node, r.path, CodeCommandDefault,
			"${"+name+"}: a default with blanks, quotes or backslashes splits differently under compose; write the command as a list",
			"variable", name)
	}
}
