package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/sreyun/docker-registry-mirrors/internal/server"
)

// runServe 运行私有化同步服务。配置全部来自环境变量，见 deploy/.env.example。
func runServe(args []string) error {
	f := newFlags("serve", "", "运行私有化同步服务（Web 页面 + HTTP API）。配置来自环境变量，见 deploy/.env.example；通常用 docker compose 部署")
	if _, err := f.parse(args); err != nil {
		return err
	}
	cfg, err := server.LoadConfig(version)
	if err != nil {
		return err
	}
	srv, err := server.New(cfg)
	if err != nil {
		return fmt.Errorf("启动失败：%w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := srv.Run(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
