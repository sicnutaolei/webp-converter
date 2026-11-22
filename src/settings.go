package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sync"
)

// Settings 是转换参数。前端提交的 JSON 与此结构对应。
type Settings struct {
	Dir                 string `json:"dir"`
	Recursive           bool   `json:"recursive"`
	Quality             int    `json:"quality"`
	Method              int    `json:"method"`
	Lossless            bool   `json:"lossless"`
	Threads             int    `json:"threads"`
	SharpYUV            bool   `json:"sharpYuv"`
	KeepMetadata        bool   `json:"keepMetadata"`
	Overwrite           bool   `json:"overwrite"`
	DeleteOriginal      bool   `json:"deleteOriginal"`
	PreserveMtime       bool   `json:"preserveMtime"`
	OutputMode          string `json:"outputMode"` // same | custom
	OutputDir           string `json:"outputDir"`
	MaxEdge             int    `json:"maxEdge"`
	MultiThreadPerImage bool   `json:"multiThreadPerImage"`
}

func defaultSettings() Settings {
	threads := runtime.NumCPU()
	if threads > 16 {
		threads = 16
	}
	if threads < 1 {
		threads = 1
	}
	return Settings{
		Recursive:     true,
		Quality:       82,
		Method:        4,
		Threads:       threads,
		SharpYUV:      true,
		KeepMetadata:  true,
		PreserveMtime: true,
		OutputMode:    "same",
		MaxEdge:       0,
	}
}

// Normalize 把参数收敛到安全范围，避免非法值进入命令行。
func (s *Settings) Normalize() {
	d := defaultSettings()
	if s.Quality < 0 || s.Quality > 100 {
		s.Quality = d.Quality
	}
	if s.Method < 0 || s.Method > 6 {
		s.Method = d.Method
	}
	if s.Threads < 1 {
		s.Threads = d.Threads
	}
	maxThreads := runtime.NumCPU() * 4
	if maxThreads < 8 {
		maxThreads = 8
	}
	if maxThreads > 64 {
		maxThreads = 64
	}
	if s.Threads > maxThreads {
		s.Threads = maxThreads
	}
	if s.MaxEdge < 0 || s.MaxEdge > 20000 {
		s.MaxEdge = 0
	}
	if s.OutputMode != "custom" {
		s.OutputMode = "same"
	}
	if s.OutputMode == "same" {
		s.OutputDir = ""
	}
}

// SettingsStore 负责把设置持久化到应用数据目录。
type SettingsStore struct {
	mu   sync.RWMutex
	path string
	cur  Settings
}

func NewSettingsStore(varDir string) *SettingsStore {
	st := &SettingsStore{
		path: filepath.Join(varDir, "settings.json"),
		cur:  defaultSettings(),
	}
	if b, err := os.ReadFile(st.path); err == nil {
		var s Settings
		if json.Unmarshal(b, &s) == nil {
			// 只恢复用户偏好，目录是否仍存在在启动时再校验。
			s.Normalize()
			st.cur = s
		}
	}
	return st
}

func (st *SettingsStore) Get() Settings {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return st.cur
}

func (st *SettingsStore) Set(s Settings) {
	st.mu.Lock()
	st.cur = s
	st.mu.Unlock()
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return
	}
	tmp := st.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, st.path)
}
