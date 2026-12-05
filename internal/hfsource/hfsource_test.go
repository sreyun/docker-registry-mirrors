package hfsource

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sreyun/docker-registry-mirrors/internal/download"
)

const sha = "f47f71177f32bcd101b7573ec9171e6a57f4f4d31148d38e382306f42996874b"

func TestModelScope(t *testing.T) {
	var gotRevision string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v1/models/Qwen/Qwen3-0.6B/repo/files") {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"Code":10010205001,"Message":"record not found"}`)
			return
		}
		gotRevision = r.URL.Query().Get("Revision")
		fmt.Fprintf(w, `{"Code":200,"Data":{"Files":[
			{"Path":".gitattributes","Type":"blob","Size":10,"Sha256":"%[1]s"},
			{"Path":"original","Type":"tree","Size":0},
			{"Path":"model.safetensors","Type":"blob","Size":1503300328,"Sha256":"%[1]s"},
			{"Path":"config.json","Type":"blob","Size":726,"Sha256":"not-a-hash"}]}}`, sha)
	}))
	defer srv.Close()
	ModelScopeEndpoint = srv.URL

	p, err := FromModelScope(context.Background(), "Qwen/Qwen3-0.6B", "main")
	if err != nil {
		t.Fatal(err)
	}
	if gotRevision != "master" {
		t.Errorf("main should map to master, got %q", gotRevision)
	}
	if len(p.Files) != 2 || p.Files[0].Path != "model.safetensors" || p.Files[0].SHA256 != sha || p.Files[1].SHA256 != "" {
		t.Fatalf("unexpected files: %+v", p.Files)
	}
	if _, err := FromModelScope(context.Background(), "nobody/x", "main"); !errors.Is(err, download.ErrNotFound) {
		t.Fatalf("missing model: want ErrNotFound, got %v", err)
	}
	// 提交 sha 在魔搭上无法对应
	if _, err := FromModelScope(context.Background(), "Qwen/Qwen3-0.6B", strings.Repeat("a", 40)); !errors.Is(err, download.ErrNotFound) {
		t.Fatalf("sha revision: want ErrNotFound, got %v", err)
	}
}

func TestHF(t *testing.T) {
	commit := strings.Repeat("c", 40)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models/Qwen/Qwen3-0.6B/revision/main":
			// model.safetensors：size 偏小（镜像站常见），lfs.size 才是真实大小
			fmt.Fprintf(w, `{"sha":%q,"private":false,"gated":false,"siblings":[
				{"rfilename":".gitattributes","size":1570},
				{"rfilename":"config.json","size":726},
				{"rfilename":"model.safetensors","size":135,"lfs":{"sha256":%q,"size":1503300328}}]}`, commit, sha)
		case "/api/models/meta-llama/Llama-3.1-8B/revision/main":
			fmt.Fprintf(w, `{"sha":%q,"private":false,"gated":"manual","siblings":[]}`, commit)
		case "/api/models/evil/model/revision/main":
			fmt.Fprintf(w, `{"sha":%q,"siblings":[{"rfilename":"../../.bashrc","size":1}]}`, commit)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p, err := FromHF(context.Background(), srv.URL, "", "Qwen/Qwen3-0.6B", "main")
	if err != nil {
		t.Fatal(err)
	}
	if p.Commit != commit || len(p.Files) != 2 {
		t.Fatalf("unexpected plan: %+v", p)
	}
	if f := p.Files[1]; f.Size != 1503300328 || f.SHA256 != sha {
		t.Fatalf("size should come from lfs.size: %+v", f)
	}
	if f := p.Files[0]; f.SHA256 != "" || f.Size != 726 {
		t.Fatalf("small file: %+v", f)
	}
	if _, err := FromHF(context.Background(), srv.URL, "", "meta-llama/Llama-3.1-8B", "main"); !errors.Is(err, ErrGated) {
		t.Fatalf("gated: want ErrGated, got %v", err)
	}
	if _, err := FromHF(context.Background(), srv.URL, "", "evil/model", "main"); err == nil {
		t.Fatal("unsafe path must be rejected")
	}
	if _, err := FromHF(context.Background(), srv.URL, "", "nobody/x", "main"); !errors.Is(err, download.ErrNotFound) {
		t.Fatalf("missing: want ErrNotFound, got %v", err)
	}
}
