package computecontainer

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

const (
	// imageProgramNodes is how many nodes are asked before the image counts as
	// unread: the first may have no way to its registry.
	imageProgramNodes   = 2
	imageProgramTimeout = 10 * time.Second // for each
)

// ImageProgram is what an image runs by itself, as one line for a shell, and
// the node that said so. A node that has the image is asked first.
func (s *Service) ImageProgram(ctx context.Context, c Caller, asked string) (dto.ComputeContainerImageProgram, string, error) {
	var out dto.ComputeContainerImageProgram
	image, err := s.requestedImage(c, asked)
	if err != nil {
		return out, "", err
	}
	nodes, err := s.imageReaders(ctx, image)
	if err != nil {
		return out, "", err
	}
	failed := errors.New("no node is there to ask")
	for _, n := range nodes[:min(len(nodes), imageProgramNodes)] {
		var program proto.ComputeContainerImageProgramResult
		if program, failed = s.imageProgramOn(ctx, n, image); failed == nil {
			out.Command = shellLine(slices.Concat(program.Entrypoint, program.Cmd))
			return out, n.UUID, nil
		}
	}
	return out, "", messages.WrapProductError(messages.ErrorComputeContainerImageUnread, "read what the image runs: "+failed.Error(),
		map[string]any{"detail": failed.Error()}, failed)
}

// imageReaders are the nodes that could run image, those that have it first.
func (s *Service) imageReaders(ctx context.Context, image string) ([]Node, error) {
	nodes, err := s.fleet.read(ctx)
	if err != nil {
		return nil, err
	}
	has, err := s.Store.NodesWithImage(image)
	if err != nil {
		return nil, err
	}
	policy := s.Store.ComputeContainerPolicy()
	var with, without []Node
	for _, n := range nodes {
		switch {
		case !n.Online || !n.Capable || !policy.Opens(n.UUID, n.Labels):
		case has[n.ID]:
			with = append(with, n)
		default:
			without = append(without, n)
		}
	}
	return append(with, without...), nil
}

func (s *Service) imageProgramOn(ctx context.Context, n Node, image string) (proto.ComputeContainerImageProgramResult, error) {
	var out proto.ComputeContainerImageProgramResult
	ctx, cancel := context.WithTimeout(ctx, imageProgramTimeout)
	defer cancel()
	candidates, err := s.Nodes.ImagePullPlan(n.ID, image, copiesOf(image))
	if err != nil {
		return out, err
	}
	raw, err := s.Nodes.CallNode(ctx, n.UUID, proto.RPCComputeContainerImageProgram, proto.ComputeContainerImageProgramParams{Image: image, ImagePullCandidates: candidates})
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(raw, &out)
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// shellLine is argv as one line for /bin/sh, which the create form offers to
// edit. The shell form of a Dockerfile is such a line already.
func shellLine(argv []string) string {
	if len(argv) == 3 && argv[0] == "/bin/sh" && argv[1] == "-c" {
		return argv[2]
	}
	words := make([]string, len(argv))
	for i, word := range argv {
		if words[i] = word; !plainWord.MatchString(word) {
			words[i] = "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
		}
	}
	return strings.Join(words, " ")
}
