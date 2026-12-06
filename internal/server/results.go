package server

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
)

// ItemResult 是同步脚本为每一项写出的结构化结果（RESULTS_FILE，每行一个 JSON），
// 用于统计、通知、漏洞扫描与已同步内容的大小。
type ItemResult struct {
	Item   string      `json:"item"`
	OK     bool        `json:"ok"`
	Kind   string      `json:"kind,omitempty"`   // image | model | file | hf
	Ref    string      `json:"ref,omitempty"`    // 主仓库中的推送地址（含标签）
	Digest string      `json:"digest,omitempty"` // 清单摘要（文件为内容的 sha256）
	Size   int64       `json:"size,omitempty"`   // 字节；镜像为单个架构的压缩大小
	Error  string      `json:"error,omitempty"`
	Scan   *ScanResult `json:"scan,omitempty"`
}

// ScanResult 是一次漏洞扫描的结论。
type ScanResult struct {
	Counts map[string]int `json:"counts,omitempty"` // CRITICAL / HIGH / MEDIUM / LOW / UNKNOWN
	Warn   bool           `json:"warn,omitempty"`   // 达到设置的级别
	Error  string         `json:"error,omitempty"`
	Report string         `json:"report,omitempty"` // 任务目录下的文件名：Trivy JSON 报告
	SBOM   string         `json:"sbom,omitempty"`   // CycloneDX SBOM
}

var sevNames = []struct{ key, label string }{{"CRITICAL", "严重"}, {"HIGH", "高危"}, {"MEDIUM", "中危"}, {"LOW", "低危"}}

// Summary 如「严重 1 · 高危 3 · 中危 10 · 低危 2」。
func (s *ScanResult) Summary() string {
	if s.Error != "" {
		return "扫描失败：" + s.Error
	}
	var parts []string
	for _, sv := range sevNames {
		parts = append(parts, fmt.Sprintf("%s %d", sv.label, s.Counts[sv.key]))
	}
	return strings.Join(parts, " · ")
}

// readResults 读取 RESULTS_FILE；同一项出现多次时以最后一次为准。
func readResults(path string) ([]ItemResult, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []ItemResult
	idx := map[string]int{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var r ItemResult
		if json.Unmarshal(sc.Bytes(), &r) != nil || r.Item == "" {
			continue
		}
		r.Item, r.Ref, r.Error = clip(r.Item, 500), clip(r.Ref, 600), clip(r.Error, 300)
		if i, ok := idx[r.Item]; ok {
			out[i] = r
			continue
		}
		idx[r.Item] = len(out)
		out = append(out, r)
		if len(out) >= 1000 {
			break
		}
	}
	return out, sc.Err()
}

// sizesFromHistory 汇总成功任务记录的大小：kind + 来源 + 标签 → 字节（最近一次）。
func sizesFromHistory(jobs []Job) map[string]int64 {
	out := map[string]int64{}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].ID < jobs[j].ID })
	for _, j := range jobs {
		for _, r := range j.Results {
			if !r.OK || r.Size <= 0 {
				continue
			}
			if kind, source, tag, ok := indexKey(j.Kind, r.Item); ok {
				out[kind+" "+source+" "+tag] = r.Size
			}
		}
	}
	return out
}
