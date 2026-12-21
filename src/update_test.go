package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCompareSemver(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.0.1", "1.0.2", -1},
		{"1.0.1", "1.0.1", 0},
		{"1.0.10", "1.0.2", 1},
		{"1.0.0", "0.9.9", 1},
		{"v1.0.2", "1.0.1", 1},
	}
	for _, c := range cases {
		if got := compareSemver(c.a, c.b); got != c.want {
			t.Errorf("compareSemver(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestUpdateCheckSuccess(t *testing.T) {
	var gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v1.0.2","html_url":"https://github.com/example/releases/tag/v1.0.2"}`))
	}))
	defer srv.Close()

	u := newUpdateChecker("1.0.1", t.TempDir())
	u.apiURL = srv.URL
	u.check()

	if gotUA != "webp-converter/1.0.1" {
		t.Errorf("User-Agent = %q", gotUA)
	}
	u.mu.RLock()
	st := u.status
	u.mu.RUnlock()
	if !st.HasUpdate || st.Latest != "1.0.2" || st.Current != "1.0.1" {
		t.Fatalf("状态不正确: %+v", st)
	}
	if st.HTMLURL == "" || st.CheckedAt == "" || st.Error != "" {
		t.Fatalf("字段缺失: %+v", st)
	}
}

func TestUpdateCheckNoUpdate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"v1.0.1","html_url":"https://github.com/example/releases/tag/v1.0.1"}`))
	}))
	defer srv.Close()

	u := newUpdateChecker("1.0.1", t.TempDir())
	u.apiURL = srv.URL
	u.check()

	u.mu.RLock()
	st := u.status
	u.mu.RUnlock()
	if st.HasUpdate {
		t.Fatal("同版本不应提示更新")
	}
	if st.HTMLURL == "" {
		t.Fatal("无更新时仍应返回 Release 页")
	}
}

func TestUpdateCheckFailure(t *testing.T) {
	u := newUpdateChecker("1.0.1", t.TempDir())
	u.apiURL = "http://127.0.0.1:1"
	start := time.Now()
	u.check()
	elapsed := time.Since(start)

	u.mu.RLock()
	st := u.status
	u.mu.RUnlock()
	if st.HasUpdate || st.Error != "check_failed" {
		t.Fatalf("失败状态不正确: %+v", st)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("失败检查耗时 %v，应低于 5 秒", elapsed)
	}

	// 接口返回缓存，不重新请求。
	rec := httptest.NewRecorder()
	u.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/update/check", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("HTTP %d", rec.Code)
	}
	var out updateStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Error != "check_failed" {
		t.Fatalf("接口响应不正确: %s", rec.Body.String())
	}
}
