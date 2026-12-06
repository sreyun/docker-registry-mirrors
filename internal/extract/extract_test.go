package extract

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"reflect"
	"strings"
	"testing"
)

func images(t *testing.T, name, s string) Result {
	t.Helper()
	r, err := Extract(name, []byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestKubernetesAndCompose(t *testing.T) {
	r := images(t, "deploy.yaml", `
apiVersion: apps/v1
kind: Deployment
spec:
  template:
    spec:
      initContainers:
        - name: init
          image: "busybox:1.37"   # 注释
      containers:
        - name: app
          image: ghcr.io/owner/app:v1
        - image: 'nginx'
---
services:
  db:
    image: postgres:${PG_VERSION:-16}
  cache:
    image: redis:${REDIS_TAG}
  tpl:
    image: "{{ .Values.image }}"
`)
	want := []string{"docker.io/library/busybox:1.37", "ghcr.io/owner/app:v1", "docker.io/library/nginx:latest", "docker.io/library/postgres:16"}
	if !reflect.DeepEqual(r.Images, want) {
		t.Fatalf("images = %v, want %v", r.Images, want)
	}
	if len(r.Warnings) != 2 {
		t.Fatalf("warnings = %v", r.Warnings)
	}
}

func TestDockerfile(t *testing.T) {
	r := images(t, "Dockerfile", `
ARG GO=1.24
FROM --platform=$BUILDPLATFORM golang:${GO}-alpine AS build
FROM build AS test
FROM scratch
FROM alpine:3.21
COPY --from=build /x /x
`)
	want := []string{"docker.io/library/golang:1.24-alpine", "docker.io/library/alpine:3.21"}
	if !reflect.DeepEqual(r.Images, want) {
		t.Fatalf("images = %v, want %v", r.Images, want)
	}
}

func TestHelmValues(t *testing.T) {
	r := images(t, "values.yaml", `
global:
  imageRegistry: ""
image:
  registry: docker.io
  repository: bitnami/nginx
  tag: 1.27.3-debian-12-r0
  pullPolicy: IfNotPresent
metrics:
  enabled: false
  image:
    registry: quay.io
    repository: prometheus/nginx-exporter
    digest: sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
sidecars:
  - name: x
    image:
      repository: busybox
      tag: "1.36"
noTag:
  image:
    repository: library/redis
`)
	want := []string{
		"docker.io/bitnami/nginx:1.27.3-debian-12-r0",
		"quay.io/prometheus/nginx-exporter@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"docker.io/library/busybox:1.36",
	}
	if !reflect.DeepEqual(Sorted(r.Images), Sorted(want)) {
		t.Fatalf("images = %v, want %v", r.Images, want)
	}
	if len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "library/redis") {
		t.Fatalf("warnings = %v", r.Warnings)
	}
}

func TestChartArchive(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	add := func(name, body string) {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(body))
	}
	add("mychart/Chart.yaml", "name: mychart\nversion: 1.0.0\n")
	add("mychart/values.yaml", "image:\n  repository: nginx\n  tag: 1.27\n")
	add("mychart/templates/deploy.yaml", "image: \"{{ .Values.image.repository }}:{{ .Values.image.tag }}\"\n")
	add("mychart/README.md", "image: should-not-be-read:1\n")
	tw.Close()
	gz.Close()
	r, err := Extract("mychart-1.0.0.tgz", buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.Images, []string{"docker.io/library/nginx:1.27"}) {
		t.Fatalf("images = %v", r.Images)
	}
}

func TestJSON(t *testing.T) {
	r := images(t, "pod.json", `{"spec":{"containers":[{"name":"a","image":"quay.io/coreos/etcd:v3.5.17"}]}}`)
	if !reflect.DeepEqual(r.Images, []string{"quay.io/coreos/etcd:v3.5.17"}) {
		t.Fatalf("images = %v", r.Images)
	}
}
