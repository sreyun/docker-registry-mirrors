package server

import (
	"io"
	"net/http"

	"github.com/sreyun/docker-registry-mirrors/internal/extract"
)

// handleExtract 从上传的 Kubernetes 清单、Helm Chart（.tgz 或 values.yaml）、docker-compose 文件、Dockerfile 中提取镜像列表。
// 请求体为文件内容，?name= 为文件名。只返回结果，不创建任务（页面把结果填进输入框，确认后再提交）。
func (s *Server) handleExtract(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<20))
	if err != nil {
		writeErr(w, http.StatusRequestEntityTooLarge, "文件不能超过 16 MB")
		return
	}
	res, err := extract.Extract(r.URL.Query().Get("name"), data)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, res)
}
