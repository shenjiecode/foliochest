// Package app runs the FolioChest remote web + MCP server.
package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/shenjiecode/keyfolio/internal/buildinfo"
	"github.com/shenjiecode/keyfolio/internal/platform"
	"github.com/shenjiecode/keyfolio/internal/server"
	"github.com/shenjiecode/keyfolio/internal/vault"
	"github.com/shenjiecode/keyfolio/web"
)

func Run() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func resolvePublicURL(explicit string, listenAddr net.Addr) (string, error) {
	if raw := strings.TrimRight(strings.TrimSpace(explicit), "/"); raw != "" {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return "", errors.New("--public-url 必须是完整的 http:// 或 https:// 根地址（不含路径），例如 https://vault.example.com")
		}
		return u.Scheme + "://" + u.Host, nil
	}
	host, port, err := net.SplitHostPort(listenAddr.String())
	if err != nil {
		return "", err
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port), nil
}

func run() error {
	configDir, err := os.UserConfigDir()
	if err != nil {
		configDir = "."
	}
	// Keep the legacy default directory name so existing installations migrate cleanly.
	defaultDataDir := envOr("FOLIOCHEST_DATA_DIR", filepath.Join(configDir, "keyfolio"))
	dataDir := flag.String("data-dir", defaultDataDir, "服务端配置目录（不放入资料库目录内）")
	deviceAlias := flag.String("device-dir", "", "兼容参数，等同于 --data-dir")
	root := flag.String("vault", envOr("FOLIOCHEST_VAULT", ""), "资料库目录；也可在网页中初始化或指定")
	listen := flag.String("listen", envOr("FOLIOCHEST_LISTEN", "0.0.0.0:7463"), "监听地址，例如 0.0.0.0:7463 或 127.0.0.1:7463")
	publicURL := flag.String("public-url", envOr("FOLIOCHEST_PUBLIC_URL", ""), "对外访问的根地址（推荐配置 HTTPS 反代域名，如 https://vault.example.com）")
	flag.Parse()

	chosenDataDir := *dataDir
	if strings.TrimSpace(*deviceAlias) != "" {
		chosenDataDir = *deviceAlias
	}
	chosenDataDir, err = platform.Canonical(chosenDataDir)
	if err != nil {
		return err
	}
	if _, _, err := net.SplitHostPort(*listen); err != nil {
		return fmt.Errorf("无效的 --listen 地址 %q: %w", *listen, err)
	}
	selectedRoot, err := resolveVaultDirectory(*root, chosenDataDir)
	if err != nil {
		return err
	}
	if selectedRoot != "" {
		if err = platform.SeparateDirectories(selectedRoot, chosenDataDir); err != nil {
			return err
		}
	}
	owner, locked, err := acquireInstance(chosenDataDir)
	if err != nil {
		return err
	}
	if !locked {
		return errors.New("该配置目录已有运行中的 FolioChest 服务实例")
	}
	defer owner.close()

	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		return fmt.Errorf("无法监听 %s：%w", *listen, err)
	}
	defer listener.Close()

	baseURL, err := resolvePublicURL(*publicURL, listener.Addr())
	if err != nil {
		return err
	}
	v := vault.New(selectedRoot)
	app, err := server.New(v, chosenDataDir, baseURL, web.Files())
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{
		Handler:           app,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}

	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				app.ExpireIdle()
				app.Access.Sweep()
				if !v.Locked() {
					_ = v.Scan()
				}
			}
		}
	}()

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		app.Access.Lock()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if srv.Shutdown(shutdown) != nil {
			_ = srv.Close()
		}
	}()

	displayRoot := selectedRoot
	if displayRoot == "" {
		displayRoot = "尚未选择资料库"
	}
	fmt.Printf("资料匣 / FolioChest Server %s\n监听: %s\n公网地址: %s\n远程 MCP: %s/mcp\n资料库: %s\n重启后需在网页端输入主密码解锁一次。\n",
		buildinfo.Version, listener.Addr().String(), baseURL, baseURL, displayRoot)

	err = srv.Serve(listener)
	stop()
	<-shutdownDone
	<-workerDone
	if err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}
