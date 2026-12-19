package cyclonedx

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"testing"
)

func TestInventoryOrdering(t *testing.T) {
	d := New("file", "kit.msi", sha256.Sum256([]byte("example")), Property{"sample", "true"})
	if _, err := d.Marshal(); err == nil {
		t.Fatal("empty contents")
	}
	d.Components = []Component{{Type: "file", Name: "z"}, {Type: "library", Name: "a", Version: "2"}, {Type: "library", Name: "a", Version: "1"}}
	first, err := d.Marshal()
	if err != nil || d.Components[0].Name != "z" || len(first) == 0 || first[len(first)-1] != '\n' {
		t.Fatal("unexpected mutation or format")
	}
	d.Components[0], d.Components[2] = d.Components[2], d.Components[0]
	second, err := d.Marshal()
	if err != nil || !bytes.Equal(first, second) {
		t.Fatal("non-deterministic")
	}
	var got Document
	if err := json.Unmarshal(second, &got); err != nil {
		t.Fatal(err)
	}
	if got.Format != "CycloneDX" || got.Spec != "1.6" || got.Version != 1 || got.Components[0].Version != "1" || got.Components[2].Name != "z" ||
		got.Compositions[0].Aggregate != "incomplete" || got.Metadata.Component.Ref != got.Compositions[0].Assemblies[0] || got.Metadata.Component.Ref != "sha256:"+got.Metadata.Component.Hashes[0].Content {
		t.Fatal("unbound inventory")
	}
	d.Compositions[0].Aggregate = "complete"
	if _, err := d.Marshal(); err == nil {
		t.Fatal("unsupported completeness claim")
	}
	d.Compositions[0].Aggregate = "incomplete"
	d.Compositions[0].Assemblies[0] = "other"
	if _, err := d.Marshal(); err == nil {
		t.Fatal("unrelated composition")
	}
}
