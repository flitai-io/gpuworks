package computecontainer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// imageFleet is saved image 7, being deleted; a method the test does not
// expect panics on the nil interface.
type imageFleet struct {
	Store
	TenantStore
	Nodes
	nodes   []uint // that hold it
	away    string // the node that is not connected
	exists  string // the node's answer to image.exists
	failing string // the method that fails
	steps   []string
}

func (f *imageFleet) DeletingSavedImagesAcrossTenants() ([]ccrow.SavedImage, error) {
	return []ccrow.SavedImage{{ID: 7, TenantID: 1, UserID: 1, Name: "mine", Ref: "ref", NodeIDs: f.nodes, Deleting: true}}, nil
}
func (f *imageFleet) ComputeContainerNodeNames([]uint) (map[uint]ccrow.NodeName, error) {
	return map[uint]ccrow.NodeName{1: {UUID: "a", Name: "node-a"}, 3: {UUID: "c", Name: "node-c"}}, nil
}
func (f *imageFleet) HasCap(node, _ string) bool { return node != f.away }
func (f *imageFleet) CallNode(_ context.Context, node, method string, _ any) (json.RawMessage, error) {
	f.steps = append(f.steps, node+" "+method)
	if method == f.failing {
		return nil, errors.New("the runtime hangs")
	}
	return json.RawMessage(f.exists), nil
}
func (f *imageFleet) RemoveSavedImage(uint) error {
	f.steps = append(f.steps, "forget it")
	return nil
}

func TestADeletedImageIsForgottenOnceItsFilesAreGone(t *testing.T) {
	const there, gone = `{"exists":true}`, `{"exists":false}`
	asked, removed := "a "+proto.RPCImageExists, "a "+proto.RPCImageRemove
	for name, c := range map[string]struct {
		fleet imageFleet
		steps []string
	}{
		"the node removes it first":   {imageFleet{nodes: []uint{1}, exists: there}, []string{asked, removed, "forget it"}},
		"removed on the node by hand": {imageFleet{nodes: []uint{1}, exists: gone}, []string{asked, "forget it"}},
		"no node holds it":            {imageFleet{}, []string{"forget it"}},
		"the node was deleted":        {imageFleet{nodes: []uint{2}}, []string{"forget it"}},
		"the node is away":            {imageFleet{nodes: []uint{1}, away: "a"}, nil},
		"the node cannot tell":        {imageFleet{nodes: []uint{1}, failing: proto.RPCImageExists}, []string{asked}},
		"the node answers nonsense":   {imageFleet{nodes: []uint{1}, exists: "?"}, []string{asked}},
		"the node fails to remove it": {imageFleet{nodes: []uint{1}, exists: there, failing: proto.RPCImageRemove}, []string{asked, removed}},
		"two nodes hold it":           {imageFleet{nodes: []uint{1, 3}, exists: gone}, []string{asked, "c " + proto.RPCImageExists, "forget it"}},
		"one of the two is away":      {imageFleet{nodes: []uint{1, 3}, exists: gone, away: "c"}, []string{asked}},
	} {
		t.Run(name, func(t *testing.T) {
			f := &c.fleet
			s := New(Config{Store: f, InTenant: func(uint) TenantStore { return f }, Nodes: f, Log: slog.New(slog.DiscardHandler)})
			if err := s.removeImages(context.Background()); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(f.steps, c.steps) {
				t.Errorf("did %v, want %v", f.steps, c.steps)
			}
		})
	}
}

// pushFleet is saved image 7, to be pushed.
type pushFleet struct {
	imageFleet
	answer string
	ended  []string
}

func (f *pushFleet) PushingSavedImagesAcrossTenants() ([]ccrow.SavedImage, error) {
	return []ccrow.SavedImage{{ID: 7, TenantID: 1, Ref: "saved:cc-1", NodeIDs: f.nodes, PushState: ccrow.ImagePushing, RegistryRef: "r.example.com/a:cc-1"}}, nil
}

func (f *pushFleet) CallNode(_ context.Context, node, method string, params any) (json.RawMessage, error) {
	if want := (proto.ComputeContainerImagePushParams{Ref: "saved:cc-1", Target: "r.example.com/a:cc-1"}); method != proto.RPCComputeContainerImagePush || params != want {
		return nil, errors.New("asked for something else")
	}
	f.steps = append(f.steps, node)
	if f.failing != "" {
		return nil, errors.New("the node is gone")
	}
	return json.RawMessage(f.answer), nil
}

func (f *pushFleet) EndSavedImagePush(id uint, target string, state ccrow.ImagePushState, message string) error {
	f.ended = append(f.ended, fmt.Sprint(id, " ", target, " ", state, " ", message))
	return nil
}

func TestASavedImageIsPushedByANodeThatHoldsIt(t *testing.T) {
	const ended = "7 r.example.com/a:cc-1 "
	both := []uint{1, 3}
	for name, c := range map[string]struct {
		fleet        pushFleet
		asked, ended []string
	}{
		"it goes on":          {pushFleet{imageFleet: imageFleet{nodes: both}, answer: `{"state":"running"}`}, []string{"a"}, nil},
		"it is there":         {pushFleet{imageFleet: imageFleet{nodes: both}, answer: `{"state":"done"}`}, []string{"a"}, []string{ended + "pushed "}},
		"the registry denies": {pushFleet{imageFleet: imageFleet{nodes: both}, answer: `{"state":"failed","message":"denied"}`}, []string{"a"}, []string{ended + "failed denied"}},
		"one node is away":    {pushFleet{imageFleet: imageFleet{nodes: both, away: "a"}, answer: `{"state":"running"}`}, []string{"c"}, nil},
		"its node is away":    {pushFleet{imageFleet: imageFleet{nodes: []uint{1}, away: "a"}}, nil, nil},
		"the call fails":      {pushFleet{imageFleet: imageFleet{nodes: both, failing: "call"}}, []string{"a"}, nil},
		"nonsense":            {pushFleet{imageFleet: imageFleet{nodes: both}, answer: "?"}, []string{"a"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := &c.fleet
			s := New(Config{Store: f, InTenant: func(uint) TenantStore { return f }, Nodes: f, Log: slog.New(slog.DiscardHandler)})
			if err := s.pushImages(t.Context()); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(f.steps, c.asked) || !slices.Equal(f.ended, c.ended) {
				t.Errorf("asked %v, ended %q; want %v, %q", f.steps, f.ended, c.asked, c.ended)
			}
		})
	}
}

func TestWhereASavedImageMayBePushed(t *testing.T) {
	image := ccrow.SavedImage{Ref: proto.ComputeContainerSnapshotRef("cc-0123456789ab", 2), NodeIDs: []uint{1}}
	const repository, target = "r.example.com:5000/a", "r.example.com:5000/a:cc-0123456789ab-2"
	with := func(change func(*ccrow.SavedImage)) ccrow.SavedImage { i := image; change(&i); return i }
	for name, c := range map[string]struct {
		image      ccrow.SavedImage
		repository string
		want       string
	}{
		"never pushed":   {image, repository, target},
		"no repository":  {image, "", ""},
		"on no node":     {with(func(i *ccrow.SavedImage) { i.NodeIDs = nil }), repository, ""},
		"being deleted":  {with(func(i *ccrow.SavedImage) { i.Deleting = true }), repository, ""},
		"being pushed":   {with(func(i *ccrow.SavedImage) { i.PushState = ccrow.ImagePushing }), repository, ""},
		"failed":         {with(func(i *ccrow.SavedImage) { i.PushState, i.RegistryRef = ccrow.ImagePushFailed, target }), repository, target},
		"there already":  {with(func(i *ccrow.SavedImage) { i.PushState, i.RegistryRef = ccrow.ImagePushed, target }), repository, ""},
		"another site's": {with(func(i *ccrow.SavedImage) { i.PushState, i.RegistryRef = ccrow.ImagePushed, "old.example.com/a:x" }), repository, target},
	} {
		if got := c.image.PushTarget(c.repository); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestTheRepositoryOfSavedImagesNamesItsRegistry(t *testing.T) {
	for value, ok := range map[string]bool{
		"": true, "registry.example.com/team/saved": true, "10.0.0.5:5000/saved": true, "docker.io/acme/my-saved_images": true,
		"acme/saved": false, "saved": false, "registry.example.com": false, "registry.example.com/": false, "https://registry.example.com/a": false,
		"registry.example.com/a:latest": false, "registry.example.com/a@sha256:0": false, "registry.example.com/A": false, "registry.example.com/a b": false,
	} {
		p := ccrow.DefaultPolicy()
		p.ImageRepository = value
		if err := p.Check(); (err == nil) != ok {
			t.Errorf("%q: %v", value, err)
		}
	}
}
