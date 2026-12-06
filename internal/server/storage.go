package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sreyun/docker-registry-mirrors/internal/download"
	"github.com/sreyun/docker-registry-mirrors/internal/huaweicloud"
	"github.com/sreyun/docker-registry-mirrors/internal/registry"
	"github.com/sreyun/docker-registry-mirrors/internal/targets"
)

// targetClient 返回访问目标仓库的 Registry 客户端（带凭据）。
func targetClient(t targets.Target, version string) *registry.Client {
	cl := registry.New(t.Registry)
	cl.UserAgent = "swr-mirror-server/" + version
	cl.Username, cl.Password = t.Credentials()
	if t.PlainHTTP {
		cl.Scheme = "http"
	}
	if t.Insecure {
		tr := registry.Transport().(*http.Transport)
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // 用户明确配置了自签名证书的内网仓库
		cl.HTTP = &http.Client{Transport: tr}
	}
	return cl
}

// deleteTag 删除目标仓库中逻辑路径 path 的一个标签。
// 华为云（配置了 AK/SK）调用 SWR 管理接口按标签删除；其他仓库按 Registry API 删除摘要——
// 该摘要还被 keep 中的标签使用时跳过（按摘要删除会连同这些标签一起删掉）。
func deleteTag(ctx context.Context, t targets.Target, version, path, tag string, keep []string) (string, error) {
	repo := t.Repo(path)
	if t.Type == targets.TypeHuawei && t.AK != "" && t.SK != "" {
		c, err := huaweicloud.New(t.AK, t.SK, t.Registry)
		if err != nil {
			return "", err
		}
		if err := c.DeleteTag(ctx, t.Namespace, repo, tag); err != nil {
			return "", err
		}
		return "已删除", nil
	}
	cl := targetClient(t, version)
	full := t.Namespace + "/" + repo
	digest, err := cl.Digest(ctx, full, tag)
	if errors.Is(err, registry.ErrNotFound) {
		return "不存在，跳过", nil
	}
	if err != nil {
		return "", err
	}
	for _, k := range keep {
		if d, err := cl.Digest(ctx, full, k); err == nil && d == digest {
			return fmt.Sprintf("与保留的标签 %s 是同一个镜像，跳过", k), nil
		}
	}
	if err := cl.Delete(ctx, full, digest); err != nil {
		var he *download.HTTPError
		if errors.As(err, &he) && he.Status == http.StatusMethodNotAllowed {
			return "", errors.New("仓库不支持通过 Registry API 删除（registry:2 需设置 REGISTRY_STORAGE_DELETE_ENABLED=true）")
		}
		return "", err
	}
	return "已删除（磁盘空间在仓库垃圾回收后释放）", nil
}

// logicalPath 把已同步内容的类别与来源换成目标仓库中的逻辑路径。
func logicalPath(kind, source string) (string, error) {
	var p string
	switch kind {
	case "image", "model":
		p = source
	case "file":
		p = "files/" + source
	case "hf":
		p = "models/" + source
	default:
		return "", fmt.Errorf("未知的类别：%q", kind)
	}
	if !targets.ValidPath(p) {
		return "", fmt.Errorf("路径不正确：%q", p)
	}
	return p, nil
}

type deleteReq struct {
	Kind   string   `json:"kind"`
	Source string   `json:"source"`
	Tags   []string `json:"tags"`
}

// handleDeleteCatalog 从全部启用的目标仓库删除已同步内容的指定标签（管理令牌）。
func (s *Server) handleDeleteCatalog(w http.ResponseWriter, r *http.Request) {
	var req deleteReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	path, err := logicalPath(req.Kind, req.Source)
	if err != nil || len(req.Tags) == 0 || len(req.Tags) > 100 {
		writeErr(w, http.StatusBadRequest, "请指定要删除的内容与标签")
		return
	}
	for _, t := range req.Tags {
		if !targets.ValidRef(t) || strings.HasPrefix(t, "sha256:") {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("标签不正确：%q", t))
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	var results []map[string]any
	for _, t := range s.targets.Get().Enabled() {
		for _, tag := range req.Tags {
			msg, err := deleteTag(ctx, t, s.cfg.Version, path, tag, nil)
			res := map[string]any{"target": t.Name, "tag": tag, "ok": err == nil, "detail": msg}
			if err != nil {
				res["detail"] = clip(err.Error(), 300)
			}
			results = append(results, res)
		}
	}
	s.catalog.Invalidate()
	writeJSON(w, map[string]any{"results": results})
}

// ---- 存储用量 ----

type storageInfo struct {
	RegistryDir   string `json:"registry_dir,omitempty"`
	RegistryBytes int64  `json:"registry_bytes"`  // 自带仓库实际占用（去重后）
	RegistryFree  int64  `json:"registry_free"`   // 所在磁盘剩余
	RegistryTotal int64  `json:"registry_total"`  // 所在磁盘总量
	DataFree      int64  `json:"data_free"`       // 数据卷（任务、临时文件）所在磁盘剩余
	DataTotal     int64  `json:"data_total"`      //
	SyncedBytes   int64  `json:"synced_bytes"`    // 任务记录中已同步内容的大小合计（未去重）
	Updated       string `json:"updated_at"`      //
	Error         string `json:"error,omitempty"` //
}

type storageCache struct {
	mu      sync.Mutex
	info    storageInfo
	expires time.Time
}

// handleStorage 返回存储用量（缓存 10 分钟：统计自带仓库的目录需要遍历全部文件）。
func (s *Server) handleStorage(w http.ResponseWriter, r *http.Request) {
	sc := &s.storage
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if time.Now().Before(sc.expires) && r.URL.Query().Get("refresh") == "" {
		writeJSON(w, sc.info)
		return
	}
	info := storageInfo{Updated: time.Now().UTC().Format(time.RFC3339)}
	if dir := os.Getenv("REGISTRY_DATA_DIR"); dir != "" {
		// 没有使用自带仓库时卷是空的（registry:2 的数据在 docker/ 目录下），不显示
		if st, err := os.Stat(filepath.Join(dir, "docker")); err == nil && st.IsDir() {
			info.RegistryDir = dir
			info.RegistryBytes, _ = dirSize(dir)
			info.RegistryFree, info.RegistryTotal = diskSpace(dir)
		}
	}
	info.DataFree, info.DataTotal = diskSpace(s.cfg.DataDir)
	for _, v := range sizesFromHistory(s.store.List(0)) {
		info.SyncedBytes += v
	}
	sc.info, sc.expires = info, time.Now().Add(10*time.Minute)
	writeJSON(w, info)
}

func dirSize(dir string) (int64, error) {
	var n int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // 无权读取的目录跳过
		}
		if d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n, err
}
