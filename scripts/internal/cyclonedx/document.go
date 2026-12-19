// Package cyclonedx writes the small, intentionally incomplete inventories
// shared by the development builders. It does not sign or execute artifacts.
package cyclonedx

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
)

type Property struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}
type Hash struct {
	Algorithm string `json:"alg"`
	Content   string `json:"content"`
}
type Component struct {
	Type       string     `json:"type"`
	Name       string     `json:"name"`
	Ref        string     `json:"bom-ref,omitempty"`
	Version    string     `json:"version,omitempty"`
	Hashes     []Hash     `json:"hashes,omitempty"`
	Properties []Property `json:"properties,omitempty"`
}
type Metadata struct {
	Component Component `json:"component"`
}
type Composition struct {
	Aggregate  string   `json:"aggregate"`
	Assemblies []string `json:"assemblies"`
}
type Document struct {
	Format       string        `json:"bomFormat"`
	Spec         string        `json:"specVersion"`
	Version      int           `json:"version"`
	Metadata     Metadata      `json:"metadata"`
	Components   []Component   `json:"components"`
	Compositions []Composition `json:"compositions"`
}

// New links this single artifact to its declared, partial composition.
func New(kind, name string, digest [32]byte, props ...Property) *Document {
	sum := hex.EncodeToString(digest[:])
	app := Component{Type: kind, Name: name, Ref: "sha256:" + sum, Hashes: []Hash{{Algorithm: "SHA-256", Content: sum}}, Properties: props}
	return &Document{Format: "CycloneDX", Spec: "1.6", Version: 1, Metadata: Metadata{Component: app}, Compositions: []Composition{{Aggregate: "incomplete", Assemblies: []string{app.Ref}}}}
}

// Marshal returns canonical build output without changing the caller's slice.
func (doc Document) Marshal() ([]byte, error) {
	if len(doc.Components) == 0 || doc.Metadata.Component.Name == "" || len(doc.Compositions) != 1 || doc.Compositions[0].Aggregate != "incomplete" || len(doc.Compositions[0].Assemblies) != 1 || doc.Compositions[0].Assemblies[0] != doc.Metadata.Component.Ref {
		return nil, errors.New("expected a partial artifact inventory")
	}
	doc.Components = append([]Component(nil), doc.Components...)
	sort.SliceStable(doc.Components, func(i, j int) bool {
		a, b := doc.Components[i], doc.Components[j]
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Version < b.Version
	})
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}
