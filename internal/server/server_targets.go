package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/sreyun/docker-registry-mirrors/internal/targets"
)

// targetReq 是新增 / 修改目标仓库的请求：密码与 SK 留空表示不修改（clear_* 为 true 时清除）。
type targetReq struct {
	targets.Target
	ClearPassword bool `json:"clear_password"`
	ClearSK       bool `json:"clear_sk"`
}

type targetInfo struct {
	targets.View
	Primary bool   `json:"primary"`
	Mirror  string `json:"mirror"` // 客户端拉取地址：[http://]<地址>/<命名空间>
}

func (s *Server) targetInfos(reqHost string) []targetInfo {
	set := s.targets.Get()
	p, _ := set.Primary()
	var out []targetInfo
	for _, v := range set.Redact() {
		out = append(out, targetInfo{View: v, Primary: !v.Disabled && v.ID == p.ID, Mirror: s.cfg.mirror(v.Target, reqHost)})
	}
	return out
}

// targetSummary 是公开的目标列表（不含账号信息），网页和客户端用来展示各目标的拉取地址。
func (s *Server) targetSummary(reqHost string) []map[string]any {
	out := []map[string]any{}
	for _, t := range s.targetInfos(reqHost) {
		if t.Disabled {
			continue
		}
		out = append(out, map[string]any{"name": t.Name, "type": t.Type, "mirror": t.Mirror, "layout": t.Layout, "primary": t.Primary})
	}
	return out
}

func (s *Server) handleListTargets(w http.ResponseWriter, r *http.Request) {
	types := []map[string]string{}
	for _, t := range []string{targets.TypeHuawei, targets.TypeAliyun, targets.TypeTencent, targets.TypeHarbor, targets.TypeGeneric} {
		types = append(types, map[string]string{"type": t, "name": targets.TypeNames[t], "layout": targets.DefaultLayout(t)})
	}
	writeJSON(w, map[string]any{"targets": s.targetInfos(r.Host), "types": types})
}

func (s *Server) decodeTarget(w http.ResponseWriter, r *http.Request) (*targetReq, bool) {
	var req targetReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式不正确")
		return nil, false
	}
	return &req, true
}

// mergeSecrets 用已保存的密码 / SK 补全请求中留空的字段。
// 只有仓库地址与类型都没变时才沿用：否则已保存的密码会被发往新的地址（可以借此套出密码），需要重新填写。
func mergeSecrets(req *targetReq, old *targets.Target) error {
	req.Normalize()                     // 补全类型（按地址识别）后再比较
	if req.Type != targets.TypeHuawei { // 只有华为云使用 AK/SK；切换类型时清除
		req.AK, req.SK = "", ""
	}
	if old == nil {
		return nil
	}
	same := req.Registry == old.Registry && req.Type == old.Type
	if req.Password == "" && !req.ClearPassword && old.Password != "" {
		if !same {
			return errors.New("修改了仓库地址或类型，请重新填写密码")
		}
		req.Password = old.Password
	}
	if req.Type == targets.TypeHuawei && req.SK == "" && !req.ClearSK && old.SK != "" {
		if !same {
			return errors.New("修改了仓库地址或类型，请重新填写 SK")
		}
		req.SK = old.SK
	}
	return nil
}

func findTarget(set *targets.Set, id string) int {
	for i, t := range set.Targets {
		if t.ID == id {
			return i
		}
	}
	return -1
}

// handleSaveTarget：POST 新增（追加到末尾；还没有目标时成为主目标），PUT 修改。
func (s *Server) handleSaveTarget(w http.ResponseWriter, r *http.Request) {
	req, ok := s.decodeTarget(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	set, err := s.targets.Update(func(set *targets.Set) error {
		if id == "" {
			req.ID = ""
			_ = mergeSecrets(req, nil)
			set.Targets = append(set.Targets, req.Target)
			return nil
		}
		i := findTarget(set, id)
		if i < 0 {
			return errNotFound
		}
		if err := mergeSecrets(req, &set.Targets[i]); err != nil {
			return err
		}
		req.ID = id
		set.Targets[i] = req.Target
		return nil
	})
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errNotFound) {
			status = http.StatusNotFound
		}
		writeErr(w, status, err.Error())
		return
	}
	s.catalog.Invalidate()
	log.Printf("目标仓库已更新（来自 %s）：共 %d 个", clientIP(r), len(set.Targets))
	writeJSON(w, map[string]any{"targets": s.targetInfos(r.Host)})
}

var errNotFound = errors.New("目标仓库不存在")

func (s *Server) handleDeleteTarget(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, err := s.targets.Update(func(set *targets.Set) error {
		i := findTarget(set, id)
		if i < 0 {
			return errNotFound
		}
		set.Targets = append(set.Targets[:i], set.Targets[i+1:]...)
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	s.catalog.Invalidate()
	writeJSON(w, map[string]any{"targets": s.targetInfos(r.Host)})
}

// handleOrderTargets 调整顺序：{"ids": [...]}，第一个启用的目标是主目标。
func (s *Server) handleOrderTargets(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	_, err := s.targets.Update(func(set *targets.Set) error {
		if len(req.IDs) != len(set.Targets) {
			return errors.New("顺序列表与目标仓库不一致，请刷新页面后重试")
		}
		next := make([]targets.Target, 0, len(req.IDs))
		for _, id := range req.IDs {
			i := findTarget(set, id)
			if i < 0 {
				return errors.New("顺序列表与目标仓库不一致，请刷新页面后重试")
			}
			next = append(next, set.Targets[i])
			set.Targets[i].ID = "" // 防止重复的 ID
		}
		set.Targets = next
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.catalog.Invalidate()
	writeJSON(w, map[string]any{"targets": s.targetInfos(r.Host)})
}

// handleTestTarget 测试连接：/api/targets/{id}/test 测试已保存的目标；/api/targets/test 测试表单中尚未保存的配置
// （带 id 时用已保存的密码补全留空的字段）。
func (s *Server) handleTestTarget(w http.ResponseWriter, r *http.Request) {
	var t targets.Target
	set := s.targets.Get()
	if id := r.PathValue("id"); id != "" {
		i := findTarget(&set, id)
		if i < 0 {
			writeErr(w, http.StatusNotFound, errNotFound.Error())
			return
		}
		t = set.Targets[i]
	} else {
		req, ok := s.decodeTarget(w, r)
		if !ok {
			return
		}
		var old *targets.Target
		if i := findTarget(&set, req.ID); req.ID != "" && i >= 0 {
			old = &set.Targets[i]
		}
		if err := mergeSecrets(req, old); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		t = req.Target
		t.Normalize()
		if err := t.Validate(); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	checks := targets.Test(ctx, t)
	ok := true
	for _, c := range checks {
		if !c.OK && !c.Warn {
			ok = false
		}
	}
	writeJSON(w, map[string]any{"ok": ok, "checks": checks, "target": fmt.Sprintf("%s/%s", t.Registry, t.Namespace)})
}
