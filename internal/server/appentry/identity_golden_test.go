package appentry

import (
	"encoding/json"
	"os"
	"testing"
)

// testdata/identity_golden.json is the platform's published contract of
// the identity header (docs/reference/app-format.md): apps in any language,
// in the apps repository among them, test their verifiers against a copy of
// it. It must hold exactly the vectors this package signs.
func TestIdentityGoldenFileIsWhatThePlatformSigns(t *testing.T) {
	raw, err := os.ReadFile("testdata/identity_golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Secret   string   `json:"secret"`
		Identity Identity `json:"identity"`
		Header   string   `json:"header"`
		AppCall  struct {
			Identity Identity `json:"identity"`
			Header   string   `json:"header"`
		} `json:"app_call"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if file.Secret != goldenSecret || file.Identity != goldenIdentity || file.Header != goldenHeader ||
		SignIdentity(file.Identity, file.Secret) != file.Header {
		t.Fatalf("account vector = %+v", file)
	}
	if file.AppCall.Header != goldenAppHeader || SignIdentity(file.AppCall.Identity, file.Secret) != file.AppCall.Header {
		t.Fatalf("app call vector = %+v", file.AppCall)
	}
}
