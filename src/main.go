package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// RuntimeConfig 保存运行期需要的基础路径与端口。
type RuntimeConfig struct {
	Port     string
	VarDir   string
	AppDest  string
	HomeDir  string
	TmpDir   string
	ShareDir string
	CWebP    string
	GifWebP  string
	Version  string
}

// App 聚合所有 HTTP 处理所需依赖。
type App struct {
	cfg      RuntimeConfig
	store    *SettingsStore
	jobs     *JobManager
	roots    []Root
	rootsMu  sync.Mutex
	rootsAt  time.Time
	scanner  *Scanner
	cwebpVer string
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func firstExisting(paths ...string) string {
	for _, p := range paths {
		if p == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func main() {
	exe, _ := os.Executable()
	exeDir := filepath.Dir(exe)

	cfg := RuntimeConfig{
		Port:     env("TRIM_SERVICE_PORT", env("WEBP_CONVERTER_PORT", "17890")),
		VarDir:   env("TRIM_PKGVAR", filepath.Join(exeDir, "..", "var")),
		AppDest:  env("TRIM_APPDEST", exeDir),
		HomeDir:  env("TRIM_PKGHOME", ""),
		TmpDir:   env("TRIM_PKGTMP", os.TempDir()),
		ShareDir: env("TRIM_APPDEST", exeDir),
		Version:  env("TRIM_APPVER", "1.0.1"),
	}

	// cwebp 与 gif2webp 与可执行文件位于同一目录。
	cwebp := firstExisting(
		os.Getenv("CWEBP"),
		filepath.Join(exeDir, "cwebp"),
	)
	if cwebp == "" {
		if p, err := execLookPath("cwebp"); err == nil {
			cwebp = p
		}
	}
	gifwebp := firstExisting(
		os.Getenv("GIF2WEBP"),
		filepath.Join(exeDir, "gif2webp"),
	)
	if gifwebp == "" {
		if p, err := execLookPath("gif2webp"); err == nil {
			gifwebp = p
		}
	}
	cfg.CWebP = cwebp
	cfg.GifWebP = gifwebp

	if err := os.MkdirAll(cfg.VarDir, 0o755); err != nil {
		log.Printf("warn: cannot create var dir %s: %v", cfg.VarDir, err)
	}

	app := &App{
		cfg:     cfg,
		store:   NewSettingsStore(cfg.VarDir),
		jobs:    NewJobManager(cfg),
		roots:   BuildRoots(),
		scanner: &Scanner{},
	}
	app.cwebpVer = app.probeCWebP()

	// 版本检查在后台进行，10 秒后首次执行，失败只写调试日志。
	updater := newUpdateChecker(cfg.Version, cfg.VarDir)
	updater.Start()

	log.Printf("webp-converter %s starting on port %s", cfg.Version, cfg.Port)
	log.Printf("cwebp: %q (%s)", cfg.CWebP, app.cwebpVer)
	log.Printf("allowed roots: %v", app.rootPaths())

	mux := http.NewServeMux()
	mux.HandleFunc("/api/state", app.handleState)
	mux.HandleFunc("/api/settings", app.handleSettings)
	mux.HandleFunc("/api/scan", app.handleScan)
	mux.HandleFunc("/api/start", app.handleStart)
	mux.HandleFunc("/api/cancel", app.handleCancel)
	mux.HandleFunc("/api/browse", app.handleBrowse)
	mux.HandleFunc("/api/roots", app.handleRoots)
	mux.HandleFunc("/api/health", app.handleHealth)
	mux.Handle("/api/update/check", updater)
	mux.Handle("/", app.staticHandler())

	srv := &http.Server{
		Handler:           withRecover(withCommonHeaders(mux)),
		ReadHeaderTimeout: 15 * time.Second,
	}

	addr := ":" + cfg.Port
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Printf("fatal: listen %s failed: %v", addr, err)
		os.Exit(1)
	}

	// 自己写 PID 文件，便于生命周期脚本准确追踪进程（setsid 可能产生额外父进程）。
	pidFile := filepath.Join(cfg.VarDir, "app.pid")
	if err := os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		log.Printf("warn: cannot write pid file: %v", err)
	}
	defer os.Remove(pidFile)

	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
		<-sig
		log.Printf("received signal, shutting down")
		app.jobs.Cancel()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	log.Printf("listening on %s", addr)
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Printf("fatal: server stopped: %v", err)
		os.Exit(1)
	}
}

func (a *App) rootPaths() []string {
	out := make([]string, 0, len(a.roots))
	for _, r := range a.roots {
		out = append(out, r.Path)
	}
	return out
}

func (a *App) probeCWebP() string {
	if a.cfg.CWebP == "" {
		return "未找到 cwebp"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := runCapture(ctx, a.cfg.CWebP, "-version")
	if err != nil {
		return "cwebp 无法执行: " + err.Error()
	}
	line := strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
	return line
}

func (a *App) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"version": a.cfg.Version,
		"cwebp":   a.cwebpVer,
		"time":    time.Now().Format(time.RFC3339),
	})
}

func (a *App) handleRoots(w http.ResponseWriter, r *http.Request) {
	a.refreshRoots()
	writeJSON(w, http.StatusOK, map[string]any{"roots": a.getRoots()})
}

func (a *App) handleState(w http.ResponseWriter, r *http.Request) {
	a.refreshRoots()
	st := a.jobs.Snapshot()
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": a.store.Get(),
		"job":      st,
		"roots":    a.getRoots(),
		"cwebp":    a.cwebpVer,
		"version":  a.cfg.Version,
		"cpu":      numCPU(),
		"port":     a.cfg.Port,
		"scanning": a.scanner.Busy(),
	})
}

func (a *App) handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	var s Settings
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&s); err != nil {
		writeErr(w, http.StatusBadRequest, "参数解析失败")
		return
	}
	s.Normalize()
	a.store.Set(s)
	writeJSON(w, http.StatusOK, map[string]any{"settings": a.store.Get()})
}

type scanRequest struct {
	Dir       string `json:"dir"`
	Recursive bool   `json:"recursive"`
}

func (a *App) handleScan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	var req scanRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "参数解析失败")
		return
	}
	a.refreshRoots()
	dir, err := a.resolveDir(req.Dir)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if a.jobs.Running() {
		writeErr(w, http.StatusConflict, "转换正在进行中")
		return
	}
	res, err := a.scanner.Scan(r.Context(), dir, req.Recursive)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	var s Settings
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&s); err != nil {
		writeErr(w, http.StatusBadRequest, "参数解析失败")
		return
	}
	s.Normalize()

	a.refreshRoots()
	dir, err := a.resolveDir(s.Dir)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.Dir = dir

	if s.OutputMode == "custom" {
		out, err := a.resolveOutputDir(s.OutputDir)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "输出目录无效: "+err.Error())
			return
		}
		if out == dir {
			s.OutputMode = "same"
			s.OutputDir = ""
		} else {
			s.OutputDir = out
		}
	}
	if a.cfg.CWebP == "" {
		writeErr(w, http.StatusInternalServerError, "未找到 cwebp 编码器，请重新安装应用")
		return
	}
	if err := a.jobs.Start(s, a.getRoots()); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	a.store.Set(s)
	writeJSON(w, http.StatusOK, map[string]any{"job": a.jobs.Snapshot()})
}

func (a *App) handleCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	ok := a.jobs.Cancel()
	writeJSON(w, http.StatusOK, map[string]any{"cancelled": ok})
}

func (a *App) handleBrowse(w http.ResponseWriter, r *http.Request) {
	a.refreshRoots()
	p := r.URL.Query().Get("path")
	dir, err := a.resolveDir(p)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	listing, err := listDirs(dir, a.getRoots())
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, listing)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

func withCommonHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func withRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("panic serving %s: %v", r.URL.Path, rec)
				http.Error(w, "internal error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func numCPU() int {
	n := 0
	if v := os.Getenv("GOMAXPROCS"); v != "" {
		if i, err := strconv.Atoi(v); err == nil && i > 0 {
			n = i
		}
	}
	if n == 0 {
		n = runtimeNumCPU()
	}
	if n < 1 {
		n = 1
	}
	return n
}

func fmtBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for x := n / unit; x >= unit; x /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
