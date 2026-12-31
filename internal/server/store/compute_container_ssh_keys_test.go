package store

import (
	"errors"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

func (f ccFixture) key(t *testing.T, tenant TenantID, user uint, name string) uint {
	t.Helper()
	k, err := f.tenant(tenant).AddSSHKey(sshkeys.Key{UserID: user, Name: name, PublicKey: "ssh-ed25519 " + name, Fingerprint: name})
	if err != nil {
		t.Fatal(err)
	}
	return k.ID
}

func keyNames(cc ccrow.ComputeContainer) []string {
	out := []string{}
	for _, k := range cc.Keys {
		out = append(out, k.Name)
	}
	slices.Sort(out)
	return out
}

func TestAContainerHasTheKeysItWasGiven(t *testing.T) {
	f := newWSFixture(t, 1)
	ten := f.tenant(DefaultTenantID)
	laptop, desk := f.key(t, DefaultTenantID, f.alice, "laptop"), f.key(t, DefaultTenantID, f.alice, "desk")
	admins := f.key(t, 2, f.carol, "carol's")
	claim := f.claim(0, f.nodes[0])
	w, err := ten.CreateComputeContainer(ccrow.ComputeContainer{UserID: f.alice, Name: "dev", Image: "u:1", Keys: []sshkeys.Key{{ID: laptop}, {ID: laptop}}}, nil, claim)
	if err != nil || !slices.Equal(keyNames(w), []string{"laptop"}) {
		t.Fatalf("created with %v, %v", keyNames(w), err)
	}
	other := f.create(t, f.alice, "other", claim)
	if _, err := ten.CreateComputeContainer(ccrow.ComputeContainer{UserID: f.alice, Name: "stolen", Image: "u:1", Keys: []sshkeys.Key{{ID: admins}}}, nil, claim); !errors.Is(err, sshkeys.ErrMissing) {
		t.Fatalf("created with another account's key: %v", err)
	}
	set := func(user uint, ids []uint, want ...string) {
		t.Helper()
		got, err := ten.SetComputeContainerSSHKeys(w.ID, user, ids)
		if err != nil || !slices.Equal(keyNames(got), want) {
			t.Fatalf("keys = %v, %v, want %v", keyNames(got), err, want)
		}
	}
	// Everybody changes their own keys only, an administrator of another tenant too.
	set(f.carol, []uint{admins}, "carol's", "laptop")
	set(f.alice, []uint{desk}, "carol's", "desk")
	set(f.carol, nil, "desk")
	if _, err := ten.SetComputeContainerSSHKeys(w.ID, f.alice, []uint{admins}); !errors.Is(err, sshkeys.ErrMissing) {
		t.Fatalf("given another account's key: %v", err)
	}
	if got := keyNames(f.get(t, w.ID)); !slices.Equal(got, []string{"desk"}) {
		t.Fatalf("a refused change left %v", got)
	}
	if got := f.get(t, other.ID); len(got.Keys) != 0 {
		t.Fatalf("another container has %v", keyNames(got))
	}
}

// The node of every container a removed key opened is told.
func TestARemovedKeyLeavesItsContainers(t *testing.T) {
	f := newWSFixture(t, 1)
	ten := f.tenant(DefaultTenantID)
	desk, laptop := f.key(t, DefaultTenantID, f.alice, "desk"), f.key(t, DefaultTenantID, f.alice, "laptop")
	with, without := f.create(t, f.alice, "with", f.claim(0, f.nodes[0])), f.create(t, f.alice, "without", f.claim(0, f.nodes[0]))
	for id, keys := range map[string][]uint{with.ID: {desk, laptop}, without.ID: {laptop}} {
		if _, err := ten.SetComputeContainerSSHKeys(id, f.alice, keys); err != nil {
			t.Fatal(err)
		}
	}
	sub := f.s.Bus.Subscribe(16, ccrow.TopicDesired)
	defer sub.Close()
	if err := ten.RemoveSSHKey(f.alice, desk); err != nil {
		t.Fatal(err)
	}
	if ev := <-sub.C(); ev.Key != with.ID {
		t.Fatalf("told the node of %s", ev.Key)
	}
	select {
	case ev := <-sub.C():
		t.Fatalf("also told the node of %s", ev.Key)
	default:
	}
	if got := keyNames(f.get(t, with.ID)); !slices.Equal(got, []string{"laptop"}) {
		t.Fatalf("keys = %v", got)
	}
}

// Containers from before the table keep the keys their owner has, not those of
// administrators.
func TestOldContainersKeepTheirOwnersKeys(t *testing.T) {
	db := openAcquisitionMigrationDB(t, "container-keys")
	for _, statement := range []string{
		"CREATE TABLE `compute_containers` (`id` text, `tenant_id` integer, `user_id` integer)",
		"CREATE TABLE `user_ssh_keys` (`id` integer, `tenant_id` integer, `user_id` integer)",
		"INSERT INTO `compute_containers` VALUES ('cc-a', 1, 10), ('cc-b', 1, 11), ('cc-c', 2, 20)",
		"INSERT INTO `user_ssh_keys` VALUES (1, 1, 1), (2, 1, 10), (3, 1, 10), (4, 2, 20)",
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := addComputeContainerSSHKeys(db); err != nil {
			t.Fatal(err)
		}
	}
	var got []ComputeContainerSSHKey
	if err := db.Order("compute_container_id, ssh_key_id").Find(&got).Error; err != nil {
		t.Fatal(err)
	}
	want := []ComputeContainerSSHKey{{"cc-a", 2}, {"cc-a", 3}, {"cc-c", 4}}
	if !slices.Equal(got, want) {
		t.Fatalf("keys = %v, want %v", got, want)
	}
}
