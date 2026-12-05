package modelpack

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestClassify(t *testing.T) {
	for p, want := range map[string]string{
		"model.safetensors":                MediaWeight,
		"model-00001-of-00004.safetensors": MediaWeight,
		"original/consolidated.00.pth":     MediaWeight,
		"qwen3-0.6b-q4_k_m.gguf":           MediaWeight,
		"config.json":                      MediaWeightConfig,
		"tokenizer.json":                   MediaWeightConfig,
		"merges.txt":                       MediaWeightConfig,
		"tokenizer.model":                  MediaWeightConfig,
		"README.md":                        MediaDoc,
		"LICENSE":                          MediaDoc,
		"modeling_qwen.py":                 MediaCode,
	} {
		if got := Classify(p); got != want {
			t.Errorf("Classify(%q) = %s, want %s", p, got, want)
		}
	}
}

func TestBuild(t *testing.T) {
	sha := strings.Repeat("a", 64)
	files := []File{
		{Path: "config.json", Size: 726, SHA256: strings.Repeat("b", 64)},
		{Path: "model.safetensors", Size: 1503300328, SHA256: sha},
		{Path: "README.md", Size: 100, SHA256: strings.Repeat("c", 64)},
	}
	info := Info{Name: "Qwen/Qwen3-0.6B", Revision: strings.Repeat("1", 40), Source: "https://huggingface.co/Qwen/Qwen3-0.6B",
		Licenses: []string{"apache-2.0"}, Created: time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)}
	cfg, man, err := Build(info, files)
	if err != nil {
		t.Fatal(err)
	}

	var c struct {
		Descriptor map[string]any `json:"descriptor"`
		Config     map[string]any `json:"config"`
		ModelFS    struct {
			Type    string   `json:"type"`
			DiffIDs []string `json:"diffIds"`
		} `json:"modelfs"`
	}
	if err := json.Unmarshal(cfg, &c); err != nil {
		t.Fatal(err)
	}
	if c.Descriptor["name"] != "Qwen3-0.6B" || c.Descriptor["vendor"] != "Qwen" || c.Descriptor["revision"] != info.Revision {
		t.Fatalf("descriptor: %v", c.Descriptor)
	}
	if c.Config["format"] != "safetensors" || c.ModelFS.Type != "layers" || len(c.ModelFS.DiffIDs) != 3 || c.ModelFS.DiffIDs[1] != "sha256:"+sha {
		t.Fatalf("config/modelfs: %+v %+v", c.Config, c.ModelFS)
	}

	var m struct {
		MediaType    string `json:"mediaType"`
		ArtifactType string `json:"artifactType"`
		Config       struct {
			MediaType string `json:"mediaType"`
			Digest    string `json:"digest"`
			Size      int    `json:"size"`
		} `json:"config"`
		Layers []struct {
			MediaType   string            `json:"mediaType"`
			Digest      string            `json:"digest"`
			Annotations map[string]string `json:"annotations"`
		} `json:"layers"`
	}
	if err := json.Unmarshal(man, &m); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(cfg)
	if m.MediaType != "application/vnd.oci.image.manifest.v1+json" || m.ArtifactType != ArtifactType ||
		m.Config.MediaType != MediaConfig || m.Config.Digest != "sha256:"+hex.EncodeToString(sum[:]) || m.Config.Size != len(cfg) {
		t.Fatalf("manifest header: %+v", m)
	}
	want := []string{MediaWeightConfig, MediaWeight, MediaDoc}
	for i, l := range m.Layers {
		if l.MediaType != want[i] || l.Annotations[AnnotationFilepath] != files[i].Path || l.Annotations[AnnotationTitle] != files[i].Path {
			t.Errorf("layer %d: %+v", i, l)
		}
	}
	if FilePath(m.Layers[1].Annotations) != "model.safetensors" || FilePath(map[string]string{AnnotationTitle: "old.bin"}) != "old.bin" {
		t.Fatal("FilePath fallback")
	}
}
