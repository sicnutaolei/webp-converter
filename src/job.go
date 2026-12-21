package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// LogEntry 是进度面板中的一行日志。
type LogEntry struct {
	T     int64  `json:"t"`
	Level string `json:"level"`
	Msg   string `json:"msg"`
}

// JobState 是前端轮询获取的任务快照。
type JobState struct {
	ID         int64      `json:"id"`
	State      string     `json:"state"` // idle | scanning | running | done | cancelled | failed
	Phase      string     `json:"phase"`
	Dir        string     `json:"dir"`
	Total      int        `json:"total"`
	Done       int        `json:"done"`
	Failed     int        `json:"failed"`
	Skipped    int        `json:"skipped"`
	BytesIn    int64      `json:"bytesIn"`
	BytesOut   int64      `json:"bytesOut"`
	StartedAt  int64      `json:"startedAt"`
	FinishedAt int64      `json:"finishedAt"`
	Active     []string   `json:"active"`
	Logs       []LogEntry `json:"logs"`
	Errors     []string   `json:"errors"`
	Settings   Settings   `json:"settings"`
	Message    string     `json:"message"`
}

type jobRun struct {
	mu       sync.Mutex
	state    JobState
	logs     []LogEntry
	errs     []string
	active   map[string]int
	outTaken map[string]bool
}

func (j *jobRun) log(level, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	j.mu.Lock()
	j.logs = append(j.logs, LogEntry{T: time.Now().UnixMilli(), Level: level, Msg: msg})
	if len(j.logs) > 400 {
		j.logs = j.logs[len(j.logs)-400:]
	}
	j.mu.Unlock()
}

func (j *jobRun) addErr(msg string) {
	j.mu.Lock()
	j.errs = append(j.errs, msg)
	if len(j.errs) > 200 {
		j.errs = j.errs[len(j.errs)-200:]
	}
	j.mu.Unlock()
}

func (j *jobRun) setActive(name string, on bool) {
	j.mu.Lock()
	if on {
		j.active[name] = 1
	} else {
		delete(j.active, name)
	}
	j.mu.Unlock()
}

// claimOutput 处理同名源文件映射到同一输出文件的情况。
func (j *jobRun) claimOutput(p string) string {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !j.outTaken[p] {
		j.outTaken[p] = true
		return p
	}
	ext := filepath.Ext(p)
	base := strings.TrimSuffix(p, ext)
	for i := 1; i < 1000; i++ {
		cand := fmt.Sprintf("%s-%d%s", base, i, ext)
		if !j.outTaken[cand] {
			j.outTaken[cand] = true
			return cand
		}
	}
	return p
}

// JobManager 管理唯一一个正在运行的转换任务。
type JobManager struct {
	cfg    RuntimeConfig
	mu     sync.Mutex
	run    *jobRun
	cancel context.CancelFunc
	seq    atomic.Int64
}

func NewJobManager(cfg RuntimeConfig) *JobManager {
	return &JobManager{cfg: cfg}
}

func (m *JobManager) Running() bool {
	m.mu.Lock()
	run := m.run
	m.mu.Unlock()
	if run == nil {
		return false
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	return run.state.State == "running"
}

func (m *JobManager) Snapshot() JobState {
	m.mu.Lock()
	run := m.run
	m.mu.Unlock()
	if run == nil {
		return JobState{State: "idle", Logs: []LogEntry{}, Errors: []string{}, Active: []string{}}
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	st := run.state
	st.Logs = append([]LogEntry{}, run.logs...)
	st.Errors = append([]string{}, run.errs...)
	st.Active = make([]string, 0, len(run.active))
	for k := range run.active {
		st.Active = append(st.Active, k)
	}
	sort.Strings(st.Active)
	return st
}

func (m *JobManager) Cancel() bool {
	m.mu.Lock()
	run := m.run
	cancel := m.cancel
	m.mu.Unlock()
	if run == nil || cancel == nil {
		return false
	}
	run.mu.Lock()
	running := run.state.State == "running"
	if running {
		run.state.Phase = "cancelling"
	}
	run.mu.Unlock()
	if running {
		cancel()
	}
	return running
}

func (m *JobManager) Start(s Settings, roots []Root) error {
	m.mu.Lock()
	if m.run != nil {
		m.run.mu.Lock()
		running := m.run.state.State == "running"
		m.run.mu.Unlock()
		if running {
			m.mu.Unlock()
			return errors.New("已有转换任务正在运行")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &jobRun{
		active:   map[string]int{},
		outTaken: map[string]bool{},
		state: JobState{
			ID:        m.seq.Add(1),
			State:     "running",
			Phase:     "scanning",
			Dir:       s.Dir,
			StartedAt: time.Now().UnixMilli(),
			Settings:  s,
		},
	}
	m.run = run
	m.cancel = cancel
	m.mu.Unlock()

	go m.execute(ctx, run, s)
	return nil
}

func (m *JobManager) execute(ctx context.Context, run *jobRun, s Settings) {
	run.log("info", "开始扫描目录：%s", s.Dir)
	files, skipped, err := collectImages(ctx, s.Dir, s.Recursive, run)
	if err != nil {
		run.mu.Lock()
		run.state.State = "failed"
		run.state.Message = err.Error()
		run.state.FinishedAt = time.Now().UnixMilli()
		run.mu.Unlock()
		run.log("error", "扫描失败：%v", err)
		return
	}

	run.mu.Lock()
	run.state.Total = len(files)
	run.state.Skipped = skipped
	run.state.Phase = "converting"
	run.mu.Unlock()

	if len(files) == 0 {
		run.log("warn", "没有找到可转换的图片")
		run.mu.Lock()
		run.state.State = "done"
		run.state.Phase = "done"
		run.state.Message = "没有找到可转换的图片"
		run.state.FinishedAt = time.Now().UnixMilli()
		run.mu.Unlock()
		return
	}
	run.log("info", "共 %d 张图片，线程数 %d，质量 %d", len(files), s.Threads, s.Quality)

	workers := s.Threads
	if workers > len(files) {
		workers = len(files)
	}
	if workers < 1 {
		workers = 1
	}

	work := make(chan string)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for f := range work {
				if ctx.Err() != nil {
					return
				}
				m.convertOne(ctx, run, s, f)
			}
		}()
	}

feed:
	for _, f := range files {
		select {
		case <-ctx.Done():
			break feed
		case work <- f:
		}
	}
	close(work)
	wg.Wait()

	run.mu.Lock()
	cancelled := ctx.Err() != nil
	if cancelled {
		run.state.State = "cancelled"
		run.state.Phase = "cancelled"
		run.state.Message = "任务已取消"
	} else {
		run.state.State = "done"
		run.state.Phase = "done"
		run.state.Message = fmt.Sprintf("完成：成功 %d，跳过 %d，失败 %d", run.state.Done, run.state.Skipped, run.state.Failed)
	}
	run.state.FinishedAt = time.Now().UnixMilli()
	done, failed, bin, bout := run.state.Done, run.state.Failed, run.state.BytesIn, run.state.BytesOut
	run.mu.Unlock()

	run.log("info", "任务结束：成功 %d，失败 %d，原始 %s，输出 %s，节省 %s",
		done, failed, fmtBytes(bin), fmtBytes(bout), fmtBytes(bin-bout))
}

func (m *JobManager) convertOne(ctx context.Context, run *jobRun, s Settings, file string) {
	name := filepath.Base(file)
	run.setActive(name, true)
	defer run.setActive(name, false)

	res, err := m.convert(ctx, run, s, file)
	cancelled := ctx.Err() != nil
	run.mu.Lock()
	switch {
	case cancelled:
		// 取消时不计入失败统计
	case res.kind == resDone:
		run.state.Done++
	case res.kind == resSkipped:
		run.state.Skipped++
	default:
		run.state.Failed++
	}
	run.state.BytesIn += res.bytesIn
	run.state.BytesOut += res.bytesOut
	run.mu.Unlock()

	if cancelled {
		return
	}
	if err != nil {
		msg := fmt.Sprintf("%s: %v", name, err)
		run.addErr(msg)
		run.log("error", msg)
	} else if res.kind == resDone {
		pct := int64(0)
		if res.bytesIn > 0 {
			pct = (res.bytesIn - res.bytesOut) * 100 / res.bytesIn
		}
		run.log("ok", "%s → %s（原 %s，节省 %d%%）", name, fmtBytes(res.bytesOut), fmtBytes(res.bytesIn), pct)
	} else if res.kind == resSkipped {
		run.log("skip", "%s 已存在，跳过", name)
	}
}

type resultKind int

const (
	resDone resultKind = iota
	resSkipped
	resFailed
)

type convResult struct {
	kind     resultKind
	bytesIn  int64
	bytesOut int64
}

func (m *JobManager) convert(ctx context.Context, run *jobRun, s Settings, file string) (convResult, error) {
	st, err := os.Stat(file)
	if err != nil {
		return convResult{kind: resFailed}, err
	}
	outPath := m.outputPath(s, file)
	if outPath == "" {
		return convResult{kind: resSkipped, bytesIn: st.Size()}, errors.New("输出路径无效")
	}
	if outPath == file {
		return convResult{kind: resSkipped, bytesIn: st.Size()}, nil
	}
	if _, err := os.Stat(outPath); err == nil && !s.Overwrite {
		return convResult{kind: resSkipped, bytesIn: st.Size()}, nil
	}
	// 同一批次中不同源文件可能映射到同一个输出名，这里做去重。
	outPath = run.claimOutput(outPath)
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return convResult{kind: resFailed, bytesIn: st.Size()}, err
	}

	// 临时名由系统生成固定短名，不继承原文件名长度，避免超长名叠加后缀后创建失败。
	tmpFile, err := os.CreateTemp(filepath.Dir(outPath), "webpconv_*.tmp")
	if err != nil {
		return convResult{kind: resFailed, bytesIn: st.Size()}, err
	}
	tmp := tmpFile.Name()
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmp)
		return convResult{kind: resFailed, bytesIn: st.Size()}, err
	}
	_ = os.Chmod(tmp, 0o644)
	defer os.Remove(tmp)

	cctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()

	var err2 error
	if strings.EqualFold(filepath.Ext(file), ".gif") {
		err2 = m.runGif2WebP(cctx, s, file, tmp)
	} else {
		err2 = m.runCWebP(cctx, s, file, tmp, st.Size())
	}
	if err2 != nil {
		if ctx.Err() != nil {
			return convResult{kind: resFailed, bytesIn: st.Size()}, errors.New("已取消")
		}
		return convResult{kind: resFailed, bytesIn: st.Size()}, err2
	}

	outStat, err := os.Stat(tmp)
	if err != nil || outStat.Size() == 0 {
		return convResult{kind: resFailed, bytesIn: st.Size()}, errors.New("输出文件为空")
	}
	if err := os.Rename(tmp, outPath); err != nil {
		return convResult{kind: resFailed, bytesIn: st.Size()}, err
	}
	if s.PreserveMtime {
		_ = os.Chtimes(outPath, st.ModTime(), st.ModTime())
	}
	if s.DeleteOriginal {
		_ = os.Remove(file)
	}
	return convResult{kind: resDone, bytesIn: st.Size(), bytesOut: outStat.Size()}, nil
}

func (m *JobManager) outputPath(s Settings, file string) string {
	var dir string
	if s.OutputMode == "custom" && s.OutputDir != "" {
		rel, err := filepath.Rel(s.Dir, file)
		if err != nil {
			return ""
		}
		dir = filepath.Join(s.OutputDir, filepath.Dir(rel))
	} else {
		dir = filepath.Dir(file)
	}
	return filepath.Join(dir, safeOutputName(dir, filepath.Base(file)))
}

// maxOutputNameBytes 为单文件名保留安全余量，低于 Linux 的 255 字节上限。
// 这样临时文件、去重后缀都不会把文件名顶到上限之外。
const maxOutputNameBytes = 200

// safeOutputName 返回可直接写入 baseDir 的安全输出文件名。
// 短名原样返回；超长名改用 webpconv_<hash>_<前缀>.webp，按 UTF-8 rune 边界截断，
// 并在目标已存在时追加 _1、_2……，全程保证总字节数不超过 maxOutputNameBytes。
func safeOutputName(baseDir, originalName string) string {
	stem := strings.TrimSuffix(originalName, filepath.Ext(originalName))
	plain := stem + ".webp"
	if len([]byte(plain)) <= maxOutputNameBytes {
		return plain
	}

	sum := sha1.Sum([]byte(originalName))
	hash := hex.EncodeToString(sum[:])[:8]
	for i := 0; i < 10000; i++ {
		cand := truncatedOutputName(stem, hash, i)
		if _, err := os.Stat(filepath.Join(baseDir, cand)); err != nil {
			return cand
		}
	}
	return truncatedOutputName(stem, hash, 10000)
}

// truncatedOutputName 构造带 hash 前缀的截断输出名。counter 为 0 时无冲突后缀。
func truncatedOutputName(stem, hash string, counter int) string {
	head := "webpconv_" + hash + "_"
	tail := ".webp"
	if counter > 0 {
		tail = fmt.Sprintf("_%d.webp", counter)
	}
	budget := maxOutputNameBytes - len(head) - len(tail)
	if budget < 0 {
		budget = 0
	}
	return head + truncateUTF8(stem, budget) + tail
}

// truncateUTF8 按 rune 边界截断，绝不切出半个 UTF-8 字符。
func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	b := []byte(s)
	n := 0
	for n < len(b) {
		_, size := utf8.DecodeRune(b[n:])
		if n+size > maxBytes {
			break
		}
		n += size
	}
	return string(b[:n])
}

func (m *JobManager) runCWebP(ctx context.Context, s Settings, in, out string, size int64) error {
	args := []string{"-quiet", "-m", fmt.Sprintf("%d", s.Method)}
	if s.Lossless {
		z := s.Quality / 11
		if z < 0 {
			z = 0
		}
		if z > 9 {
			z = 9
		}
		args = append(args, "-lossless", "-z", fmt.Sprintf("%d", z))
	} else {
		args = append(args, "-q", fmt.Sprintf("%d", s.Quality))
	}
	if s.SharpYUV && !s.Lossless {
		args = append(args, "-sharp_yuv")
	}
	if !s.KeepMetadata {
		args = append(args, "-metadata", "none")
	}
	if s.MultiThreadPerImage {
		args = append(args, "-mt")
	}
	if s.MaxEdge > 0 {
		if w, h, ok := imageSize(in); ok {
			nw, nh := fitWithin(w, h, s.MaxEdge)
			if nw != w || nh != h {
				args = append(args, "-resize", fmt.Sprintf("%d", nw), fmt.Sprintf("%d", nh))
			}
		}
	}
	args = append(args, in, "-o", out)
	_, err := runCapture(ctx, m.cfg.CWebP, args...)
	return err
}

func (m *JobManager) runGif2WebP(ctx context.Context, s Settings, in, out string) error {
	if m.cfg.GifWebP == "" {
		return errors.New("缺少 gif2webp，无法处理 GIF")
	}
	args := []string{"-quiet", "-m", fmt.Sprintf("%d", s.Method)}
	if s.Lossless {
		args = append(args, "-q", "100")
	} else {
		args = append(args, "-lossy", "-q", fmt.Sprintf("%d", s.Quality))
	}
	if s.MultiThreadPerImage {
		args = append(args, "-mt")
	}
	args = append(args, in, "-o", out)
	_, err := runCapture(ctx, m.cfg.GifWebP, args...)
	return err
}

// collectImages 遍历目录收集待转换文件。
func collectImages(ctx context.Context, dir string, recursive bool, run *jobRun) ([]string, int, error) {
	var files []string
	skipped := 0
	seen := 0
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if path == dir {
				return err
			}
			skipped++
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			name := d.Name()
			if path != dir && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "@")) {
				return filepath.SkipDir
			}
			if !recursive && path != dir {
				return filepath.SkipDir
			}
			return nil
		}
		seen++
		if !IsSupportedImage(path) {
			return nil
		}
		files = append(files, path)
		if seen%500 == 0 {
			run.mu.Lock()
			run.state.Phase = "scanning"
			run.state.Message = fmt.Sprintf("已发现 %d 张图片", len(files))
			run.mu.Unlock()
		}
		return nil
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		return nil, 0, err
	}
	sort.Strings(files)
	return files, skipped, nil
}

func imageSize(path string) (int, int, bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return 0, 0, false
	}
	return cfg.Width, cfg.Height, true
}

func fitWithin(w, h, maxEdge int) (int, int) {
	if w <= maxEdge && h <= maxEdge {
		return w, h
	}
	if w >= h {
		return maxEdge, int(float64(h)*float64(maxEdge)/float64(w) + 0.5)
	}
	return int(float64(w)*float64(maxEdge)/float64(h) + 0.5), maxEdge
}

func runCapture(ctx context.Context, bin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	var sb strings.Builder
	cmd.Stdout = &sb
	cmd.Stderr = &sb
	err := cmd.Run()
	out := sb.String()
	if err != nil {
		msg := strings.TrimSpace(out)
		if len(msg) > 400 {
			msg = msg[len(msg)-400:]
		}
		if msg == "" {
			return out, err
		}
		return out, fmt.Errorf("%v: %s", err, msg)
	}
	return out, nil
}

// Scanner 用于开始前预估文件数量。
type Scanner struct {
	busy atomic.Bool
}

func (s *Scanner) Busy() bool { return s.busy.Load() }

type ScanResult struct {
	Count   int            `json:"count"`
	Bytes   int64          `json:"bytes"`
	ByExt   map[string]int `json:"byExt"`
	Elapsed int64          `json:"elapsed"`
}

func (s *Scanner) Scan(ctx context.Context, dir string, recursive bool) (*ScanResult, error) {
	if !s.busy.CompareAndSwap(false, true) {
		return nil, errors.New("正在扫描中，请稍候")
	}
	defer s.busy.Store(false)

	start := time.Now()
	res := &ScanResult{ByExt: map[string]int{}}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			name := d.Name()
			if path != dir && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "@")) {
				return filepath.SkipDir
			}
			if !recursive && path != dir {
				return filepath.SkipDir
			}
			return nil
		}
		if !IsSupportedImage(path) {
			return nil
		}
		st, err := d.Info()
		if err == nil {
			res.Bytes += st.Size()
		}
		res.Count++
		res.ByExt[strings.ToLower(filepath.Ext(path))]++
		return nil
	})
	if err != nil {
		return nil, err
	}
	res.Elapsed = time.Since(start).Milliseconds()
	return res, nil
}
