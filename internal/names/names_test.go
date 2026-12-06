package names

import "testing"

// 期望值与 .github/scripts 中 bash 实现的输出一致（见各同步脚本）。
func TestImage(t *testing.T) {
	cases := map[string]string{
		"nginx":                                      "docker.io/library/nginx:latest",
		"nginx:1.27":                                 "docker.io/library/nginx:1.27",
		"vllm/vllm-openai:qwen4":                     "docker.io/vllm/vllm-openai:qwen4",
		"docker://nginx":                             "docker.io/library/nginx:latest",
		"index.docker.io/library/redis:7":            "docker.io/library/redis:7",
		"ghcr.io/a/b":                                "ghcr.io/a/b:latest",
		"registry.k8s.io/pause:3.9":                  "registry.k8s.io/pause:3.9",
		"localhost:5000/x/y:z":                       "localhost:5000/x/y:z",
		"registry.ollama.ai/qwen3:0.6b":              "registry.ollama.ai/library/qwen3:0.6b",
		"ollama.com/library/gpt-oss:20b":             "registry.ollama.ai/library/gpt-oss:20b",
		" https://quay.io/prometheus/prometheus:v2 ": "quay.io/prometheus/prometheus:v2",
		"busybox@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec": "docker.io/library/busybox@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec",
	}
	for in, want := range cases {
		got, err := Image(in)
		if err != nil || got != want {
			t.Errorf("Image(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "Nginx", "a/b;rm -rf /", "a/$(id)", "docker.io/", "x:y:z:w"} {
		if got, err := Image(bad); err == nil {
			t.Errorf("Image(%q) = %q; want error", bad, got)
		}
	}
}

func TestSplitRef(t *testing.T) {
	for in, want := range map[string][2]string{
		"docker.io/library/nginx:1.27": {"docker.io/library/nginx", "1.27"},
		"localhost:5000/x/y":           {"localhost:5000/x/y", "latest"},
		"localhost:5000/x/y:z":         {"localhost:5000/x/y", "z"},
		"docker.io/a/b@sha256:abc":     {"docker.io/a/b", "sha256:abc"},
	} {
		if r, tag := SplitRef(in); r != want[0] || tag != want[1] {
			t.Errorf("SplitRef(%q) = %q %q", in, r, tag)
		}
	}
}

func TestOllama(t *testing.T) {
	for in, want := range map[string][2]string{
		"qwen3:0.6b":                             {"library/qwen3", "0.6b"},
		"qwen3":                                  {"library/qwen3", "latest"},
		"library/qwen3:0.6b":                     {"library/qwen3", "0.6b"},
		"registry.ollama.ai/library/smollm:135m": {"library/smollm", "135m"},
		"https://ollama.com/library/gpt-oss:20b": {"library/gpt-oss", "20b"},
		"huihui_ai/qwen3-abliterated:8b":         {"huihui_ai/qwen3-abliterated", "8b"},
	} {
		n, tag, err := Ollama(in)
		if err != nil || n != want[0] || tag != want[1] {
			t.Errorf("Ollama(%q) = %q %q %v; want %v", in, n, tag, err, want)
		}
	}
	for _, bad := range []string{"", "a/b/c:1", "Qwen3"} {
		if n, _, err := Ollama(bad); err == nil {
			t.Errorf("Ollama(%q) = %q; want error", bad, n)
		}
	}
}

func TestHF(t *testing.T) {
	for in, want := range map[string][2]string{
		"Qwen/Qwen3-0.6B":                                          {"Qwen/Qwen3-0.6B", "main"},
		"https://huggingface.co/Qwen/Qwen3-0.6B/":                  {"Qwen/Qwen3-0.6B", "main"},
		"hf.co/deepseek-ai/DeepSeek-R1-Distill-Qwen-1.5B/tree/v2":  {"deepseek-ai/DeepSeek-R1-Distill-Qwen-1.5B", "v2"},
		"Qwen/Qwen3-0.6B@c1899de289a04d12100db370d81485cdf75e47ca": {"Qwen/Qwen3-0.6B", "c1899de289a04d12100db370d81485cdf75e47ca"},
	} {
		n, r, err := HF(in)
		if err != nil || n != want[0] || r != want[1] {
			t.Errorf("HF(%q) = %q %q %v; want %v", in, n, r, err, want)
		}
	}
	for _, bad := range []string{"qwen3", "Qwen/../etc", "a/b;rm", "a/b@-x"} {
		if _, _, err := HF(bad); err == nil {
			t.Errorf("HF(%q): want error", bad)
		}
	}
	if got := HFRepo("Qwen/Qwen3-0.6B"); got != "models/huggingface.co/qwen/qwen3-0.6b" {
		t.Errorf("HFRepo = %q", got)
	}
}

func TestFile(t *testing.T) {
	cases := []struct{ in, repo, tag, file string }{
		{"https://github.com/derailed/k9s/releases/download/v0.32.5/k9s_Linux_amd64.tar.gz", "files/github.com/derailed/k9s", "v0.32.5__k9s_Linux_amd64.tar.gz", "k9s_Linux_amd64.tar.gz"},
		{"github.com/jqlang/jq/releases/download/jq-1.8.2/jq-linux-amd64", "files/github.com/jqlang/jq", "jq-1.8.2__jq-linux-amd64", "jq-linux-amd64"},
		{"https://github.com/Foo/Bar.js/releases/download/v1.0.0+build.5/a%2Bb.zip?x=1", "files/github.com/foo/bar.js", "v1.0.0-build.5__a-2Bb.zip", "a%2Bb.zip"},
	}
	for _, c := range cases {
		_, repo, tag, file, err := File(c.in)
		if err != nil || repo != c.repo || tag != c.tag || file != c.file {
			t.Errorf("File(%q) = %q %q %q %v", c.in, repo, tag, file, err)
		}
	}
	for _, bad := range []string{"https://example.com/x.tar.gz", "https://github.com/a/b/releases/download/v1/$(id)"} {
		if _, _, _, _, err := File(bad); err == nil {
			t.Errorf("File(%q): want error", bad)
		}
	}
}

func TestSafeRelPath(t *testing.T) {
	for p, want := range map[string]bool{
		"config.json": true, "original/params.json": true, "a/b/c.safetensors": true,
		"../x": false, "/etc/passwd": false, "a/../../x": false, ".hidden": false, "a\\b": false, "": false, "C:/x": false,
	} {
		if got := SafeRelPath(p); got != want {
			t.Errorf("SafeRelPath(%q) = %v; want %v", p, got, want)
		}
	}
}

func TestClassify(t *testing.T) {
	for _, c := range []struct{ in, kind, title string }{
		{"nginx", KindImage, "docker.io/library/nginx:latest"},
		{"ollama.com/library/qwen3:0.6b", KindImage, "registry.ollama.ai/library/qwen3:0.6b"},
		{"https://huggingface.co/Qwen/Qwen3-0.6B", KindHF, "huggingface.co/Qwen/Qwen3-0.6B"},
		{"hf.co/Qwen/Qwen3-0.6B@dev", KindHF, "huggingface.co/Qwen/Qwen3-0.6B@dev"},
		{"https://github.com/jqlang/jq/releases/download/jq-1.8.2/jq-linux-amd64", KindFile, "https://github.com/jqlang/jq/releases/download/jq-1.8.2/jq-linux-amd64"},
	} {
		kind, title, err := Classify(c.in)
		if err != nil || kind != c.kind || title != c.title {
			t.Errorf("Classify(%q) = %q %q %v，期望 %q %q", c.in, kind, title, err, c.kind, c.title)
		}
	}
}
