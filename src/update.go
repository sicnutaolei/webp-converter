package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const githubRepo = "sicnutaolei/webp-converter"

// updateStatus 是 /api/update/check 的响应体。失败时只带 error 字段。
type updateStatus struct {
	HasUpdate bool   `json:"has_update"`
	Latest    string `json:"latest,omitempty"`
	Current   string `json:"current"`
	HTMLURL   string `json:"html_url,omitempty"`
	CheckedAt string `json:"checked_at,omitempty"`
	Error     string `json:"error,omitempty"`
}

// updateChecker 在内存中缓存最近一次检查结果，前端轮询不会打到 GitHub API。
type updateChecker struct {
	mu      sync.RWMutex
	status  updateStatus
	client  *http.Client
	current string
	varDir  string
	apiURL  string
}

func newUpdateChecker(current, varDir string) *updateChecker {
	return &updateChecker{
		current: current,
		varDir:  varDir,
		apiURL:  "https://api.github.com/repos/" + githubRepo + "/releases/latest",
		client:  &http.Client{Timeout: 5 * time.Second},
		status:  updateStatus{Current: current},
	}
}

// Start 在启动 10 秒后异步检查一次，之后每 24 小时一次，不阻塞服务启动。
func (u *updateChecker) Start() {
	time.AfterFunc(10*time.Second, func() {
		u.check()
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			u.check()
		}
	})
}

// ServeHTTP 直接返回缓存结果。
func (u *updateChecker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	u.mu.RLock()
	st := u.status
	u.mu.RUnlock()
	writeJSON(w, http.StatusOK, st)
}

func (u *updateChecker) check() {
	req, err := http.NewRequest(http.MethodGet, u.apiURL, nil)
	if err != nil {
		u.fail(err)
		return
	}
	req.Header.Set("User-Agent", "webp-converter/"+u.current)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := u.client.Do(req)
	if err != nil {
		u.fail(err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		u.fail(fmt.Errorf("GitHub API 返回 %d", resp.StatusCode))
		return
	}

	var rel struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel); err != nil {
		u.fail(err)
		return
	}
	latest := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	if latest == "" {
		u.fail(errors.New("release 缺少 tag_name"))
		return
	}
	htmlURL := strings.TrimSpace(rel.HTMLURL)
	if htmlURL == "" {
		htmlURL = "https://github.com/" + githubRepo + "/releases"
	}

	u.mu.Lock()
	u.status = updateStatus{
		HasUpdate: compareSemver(latest, u.current) > 0,
		Latest:    latest,
		Current:   u.current,
		HTMLURL:   htmlURL,
		CheckedAt: time.Now().Format(time.RFC3339),
	}
	u.mu.Unlock()
}

// fail 只写调试日志，不向用户暴露错误。
func (u *updateChecker) fail(err error) {
	u.debugf("update check failed: %v", err)
	u.mu.Lock()
	u.status = updateStatus{HasUpdate: false, Current: u.current, Error: "check_failed"}
	u.mu.Unlock()
}

func (u *updateChecker) debugf(format string, args ...any) {
	if u.varDir == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(u.varDir, "update-check.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintf(f, "%s %s\n", time.Now().Format(time.RFC3339), fmt.Sprintf(format, args...))
}

// compareSemver 比较 major.minor.patch，忽略 v 前缀与预发布/构建后缀。
// a > b 返回 1，a < b 返回 -1，相等返回 0。
func compareSemver(a, b string) int {
	pa, pb := parseSemver(a), parseSemver(b)
	for i := 0; i < 3; i++ {
		if pa[i] > pb[i] {
			return 1
		}
		if pa[i] < pb[i] {
			return -1
		}
	}
	return 0
}

func parseSemver(s string) [3]int {
	var out [3]int
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	for i := 0; i < 3 && i < len(parts); i++ {
		n, err := strconv.Atoi(parts[i])
		if err == nil {
			out[i] = n
		}
	}
	return out
}
