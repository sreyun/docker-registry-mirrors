// Package modelpack 把 HuggingFace 模型文件打包为符合 CNCF ModelPack 规范的 OCI 制品清单
// （https://github.com/modelpack/model-spec）：每个文件一层（.raw，不打包、不压缩），
// 按用途标记为权重 / 权重配置 / 文档 / 代码，config 记录模型来源与版本。
//
// 为兼容已有客户端（tools/hf-pull.sh、swr-mirror hf、dlmodel），每层同时保留
// org.opencontainers.image.title 注解；新客户端优先读取 ModelPack 的 org.cncf.model.filepath。
package modelpack

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path"
	"strings"
	"time"
)

// ModelPack 规范中的类型与注解
const (
	ArtifactType      = "application/vnd.cncf.model.manifest.v1+json"
	MediaConfig       = "application/vnd.cncf.model.config.v1+json"
	MediaWeight       = "application/vnd.cncf.model.weight.v1.raw"
	MediaWeightConfig = "application/vnd.cncf.model.weight.config.v1.raw"
	MediaDoc          = "application/vnd.cncf.model.doc.v1.raw"
	MediaCode         = "application/vnd.cncf.model.code.v1.raw"

	AnnotationFilepath = "org.cncf.model.filepath"
	AnnotationTitle    = "org.opencontainers.image.title" // 兼容旧客户端
	AnnotationSource   = "org.opencontainers.image.source"
	AnnotationRevision = "org.opencontainers.image.revision"
)

var weightExt = map[string]string{
	".safetensors": "safetensors", ".gguf": "gguf", ".onnx": "onnx", ".bin": "pytorch", ".pt": "pytorch",
	".pth": "pytorch", ".ckpt": "pytorch", ".h5": "tensorflow", ".keras": "tensorflow", ".msgpack": "flax",
	".npz": "numpy", ".tflite": "tflite",
}

// Classify 按文件路径判断层类型。
func Classify(p string) string {
	base := strings.ToLower(path.Base(p))
	ext := path.Ext(base)
	switch {
	case weightExt[ext] != "":
		return MediaWeight
	case ext == ".md" || strings.HasPrefix(base, "readme") || strings.HasPrefix(base, "license") ||
		strings.HasPrefix(base, "licence") || strings.HasPrefix(base, "notice") || ext == ".pdf":
		return MediaDoc
	case ext == ".py" || ext == ".ipynb" || ext == ".sh":
		return MediaCode
	default: // config.json、tokenizer.json、merges.txt、*.model 等推理时需要的配置
		return MediaWeightConfig
	}
}

// File 是模型中的一个文件。
type File struct {
	Path   string
	Size   int64
	SHA256 string // 不含 sha256: 前缀
}

// Info 是写入 config.descriptor 的模型信息。
type Info struct {
	Name     string // 组织/模型，如 Qwen/Qwen3-0.6B
	Revision string // 完整提交 sha
	Source   string // 来源地址
	Licenses []string
	Created  time.Time
}

type descriptor struct {
	MediaType   string            `json:"mediaType"`
	Digest      string            `json:"digest"`
	Size        int64             `json:"size"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// Build 生成 config 与清单（均为 JSON 字节）。
func Build(info Info, files []File) (config, manifest []byte, err error) {
	org, model, _ := strings.Cut(info.Name, "/")
	diffIDs := make([]string, 0, len(files))
	layers := make([]descriptor, 0, len(files))
	format := ""
	for _, f := range files {
		d := "sha256:" + f.SHA256
		diffIDs = append(diffIDs, d) // .raw 层不压缩，DiffID 即层摘要
		mt := Classify(f.Path)
		if mt == MediaWeight && format == "" {
			format = weightExt[path.Ext(strings.ToLower(f.Path))]
		}
		layers = append(layers, descriptor{MediaType: mt, Digest: d, Size: f.Size,
			Annotations: map[string]string{AnnotationFilepath: f.Path, AnnotationTitle: f.Path}})
	}
	created := info.Created.UTC().Format(time.RFC3339)
	cfg := map[string]any{
		"descriptor": map[string]any{
			"createdAt": created,
			"name":      model,
			"vendor":    org,
			"sourceURL": info.Source,
			"revision":  info.Revision,
			"licenses":  info.Licenses,
		},
		"config":  map[string]any{"format": format},
		"modelfs": map[string]any{"type": "layers", "diffIds": diffIDs},
	}
	if len(info.Licenses) == 0 {
		delete(cfg["descriptor"].(map[string]any), "licenses")
	}
	if format == "" {
		cfg["config"] = map[string]any{}
	}
	if config, err = json.Marshal(cfg); err != nil {
		return nil, nil, err
	}
	sum := sha256.Sum256(config)
	m := map[string]any{
		"schemaVersion": 2,
		"mediaType":     "application/vnd.oci.image.manifest.v1+json",
		"artifactType":  ArtifactType,
		"config":        descriptor{MediaType: MediaConfig, Digest: "sha256:" + hex.EncodeToString(sum[:]), Size: int64(len(config))},
		"layers":        layers,
		"annotations":   map[string]string{AnnotationSource: info.Source, AnnotationRevision: info.Revision},
	}
	manifest, err = json.Marshal(m)
	return config, manifest, err
}

// FilePath 返回层对应的文件路径：优先 ModelPack 注解，其次 OCI 标题注解（旧格式）。
func FilePath(annotations map[string]string) string {
	if p := annotations[AnnotationFilepath]; p != "" {
		return p
	}
	return annotations[AnnotationTitle]
}
