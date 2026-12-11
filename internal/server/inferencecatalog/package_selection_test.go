package inferencecatalog

import (
	"io/fs"
	"testing"
)

func TestSelectedSpecCarriesItsAssetAndReadme(t *testing.T) {
	root := packageFixture(t)
	pkg, err := LoadPackage(root)
	if err != nil {
		t.Fatal(err)
	}
	m := pkg.Catalog.Models[0]
	catalog, tree, err := (Archive{Package: pkg, FS: root}).SelectSpec(m.ModelID, m.Specs[0].Name)
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Models) != 1 || len(catalog.Models[0].Specs) != 1 {
		t.Fatal("selection expanded")
	}
	for _, file := range []string{m.ReadmeEN, m.ReadmeZHCN, m.Specs[0].Assets[0].File} {
		if file == "" {
			continue
		}
		name := "models/" + m.ModelID + "/" + file
		got, err := fs.ReadFile(tree, name)
		if err != nil || string(got) != string(root[name].Data) {
			t.Fatalf("selected file %s: %v", file, err)
		}
	}
}
