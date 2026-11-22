package main

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Root 是一个允许浏览/转换的顶层目录。
type Root struct {
	Path  string `json:"path"`
	Label string `json:"label"`
	Kind  string `json:"kind"` // authorized | share | volume | app
}

// BuildRoots 汇总用户授权目录、共享目录与应用数据目录。
func BuildRoots() []Root {
	roots := make([]Root, 0, 8)
	add := func(p, label, kind string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		p = filepath.Clean(p)
		if !filepath.IsAbs(p) {
			return
		}
		st, err := os.Stat(p)
		if err != nil || !st.IsDir() {
			return
		}
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			real = p
		}
		for _, r := range roots {
			if r.Path == real {
				return
			}
		}
		if label == "" {
			label = filepath.Base(real)
			if label == "" || label == string(filepath.Separator) {
				label = real
			}
		}
		roots = append(roots, Root{Path: real, Label: label, Kind: kind})
	}

	// 1. 用户在应用设置中授权的目录（推荐方式）
	for _, p := range splitPaths(os.Getenv("TRIM_DATA_ACCESSIBLE_PATHS")) {
		add(p, "", "authorized")
	}
	// 2. 应用声明的共享目录
	for _, p := range splitPaths(os.Getenv("TRIM_DATA_SHARE_PATHS")) {
		add(p, "", "share")
	}
	// 3. 应用自身的数据目录，作为保底可写位置
	if v := os.Getenv("TRIM_PKGVAR"); v != "" {
		add(filepath.Join(v, "output"), "应用数据/output", "app")
	}
	if h := os.Getenv("TRIM_PKGHOME"); h != "" {
		add(h, "应用主目录", "app")
	}
	if dest := os.Getenv("TRIM_APPDEST"); dest != "" {
		if entries, err := os.ReadDir(filepath.Join(dest, "..", "shares")); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					add(filepath.Join(dest, "..", "shares", e.Name()), "", "share")
				}
			}
		}
	}
	// 4. 可读取的存储空间根目录，方便在已授权 ACL 的情况下直接浏览
	for i := 1; i <= 9; i++ {
		p := "/vol" + strconv.Itoa(i)
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			if f, err := os.Open(p); err == nil {
				f.Close()
				add(p, "存储空间 "+p, "volume")
			}
		}
	}

	sort.SliceStable(roots, func(i, j int) bool {
		rank := func(k string) int {
			switch k {
			case "authorized":
				return 0
			case "share":
				return 1
			case "volume":
				return 2
			default:
				return 3
			}
		}
		return rank(roots[i].Kind) < rank(roots[j].Kind)
	})
	return roots
}

func splitPaths(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, string(os.PathListSeparator))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func isWithin(path, root string) bool {
	if path == root {
		return true
	}
	if !strings.HasPrefix(path, root) {
		return false
	}
	if strings.HasSuffix(root, string(filepath.Separator)) {
		return true
	}
	return path[len(root)] == filepath.Separator
}

func withinAny(path string, roots []Root) bool {
	for _, r := range roots {
		if isWithin(path, r.Path) {
			return true
		}
	}
	return false
}

// refreshRoots 重新读取授权目录，用户刚在应用设置中授权后无需重启即可看到。
func (a *App) refreshRoots() {
	a.rootsMu.Lock()
	defer a.rootsMu.Unlock()
	if time.Since(a.rootsAt) < 5*time.Second && len(a.roots) > 0 {
		return
	}
	a.roots = BuildRoots()
	a.rootsAt = time.Now()
}

func (a *App) getRoots() []Root {
	a.rootsMu.Lock()
	defer a.rootsMu.Unlock()
	out := make([]Root, len(a.roots))
	copy(out, a.roots)
	return out
}

// resolveDir 校验并规范化用户提交的目录，拒绝越权与目录穿越。
func (a *App) resolveDir(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", errors.New("请先选择目录")
	}
	if !filepath.IsAbs(p) {
		return "", errors.New("请使用绝对路径")
	}
	p = filepath.Clean(p)
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", errors.New("目录不存在或不可访问: " + p)
	}
	st, err := os.Stat(real)
	if err != nil || !st.IsDir() {
		return "", errors.New("不是有效目录: " + p)
	}
	roots := a.getRoots()
	if len(roots) == 0 {
		return "", errors.New("当前没有可访问的目录，请先在「应用设置 - 授权目录」中授权")
	}
	if !withinAny(real, roots) {
		return "", errors.New("该目录未授权，请先在「应用设置 - 授权目录」中授权此目录")
	}
	return real, nil
}

// resolveOutputDir 校验输出目录。允许目录尚不存在（转换时会自动创建），
// 但最近的已存在上级目录必须位于授权范围内。
func (a *App) resolveOutputDir(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", errors.New("请选择输出目录")
	}
	if !filepath.IsAbs(p) {
		return "", errors.New("请使用绝对路径")
	}
	p = filepath.Clean(p)
	roots := a.getRoots()
	if len(roots) == 0 {
		return "", errors.New("当前没有可访问的目录，请先在「应用设置 - 授权目录」中授权")
	}
	if st, err := os.Stat(p); err == nil {
		if !st.IsDir() {
			return "", errors.New("输出路径不是目录")
		}
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			return "", errors.New("输出目录不可访问")
		}
		if !withinAny(real, roots) {
			return "", errors.New("输出目录未授权，请先在「应用设置 - 授权目录」中授权")
		}
		return real, nil
	}
	ancestor := p
	for {
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			break
		}
		ancestor = parent
		if st, err := os.Stat(ancestor); err == nil && st.IsDir() {
			break
		}
	}
	real, err := filepath.EvalSymlinks(ancestor)
	if err != nil {
		return "", errors.New("输出目录不可访问")
	}
	if !withinAny(real, roots) {
		return "", errors.New("输出目录未授权，请先在「应用设置 - 授权目录」中授权")
	}
	return p, nil
}

// DirEntry 是目录浏览接口返回的子目录。
type DirEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Writable  bool   `json:"writable"`
	ImageHint bool   `json:"imageHint"`
}

// Listing 是目录浏览结果。
type Listing struct {
	Path   string     `json:"path"`
	Parent string     `json:"parent"`
	Roots  []Root     `json:"roots"`
	IsRoot bool       `json:"isRoot"`
	Dirs   []DirEntry `json:"dirs"`
}

func listDirs(dir string, roots []Root) (*Listing, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, errors.New("无法读取目录: " + err.Error())
	}
	res := &Listing{Path: dir, Roots: roots}
	dirs := make([]DirEntry, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "@") {
			continue
		}
		full := filepath.Join(dir, name)
		entry := DirEntry{Name: name, Path: full}
		entry.Writable = canWrite(full)
		entry.ImageHint = hasImagesQuick(full)
		dirs = append(dirs, entry)
	}
	sort.Slice(dirs, func(i, j int) bool {
		return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name)
	})
	res.Dirs = dirs

	for _, r := range roots {
		if r.Path == dir {
			res.IsRoot = true
			break
		}
	}
	if !res.IsRoot {
		parent := filepath.Dir(dir)
		if parent != dir {
			if real, err := filepath.EvalSymlinks(parent); err == nil {
				for _, r := range roots {
					if isWithin(real, r.Path) {
						res.Parent = real
						break
					}
				}
			}
		}
	}
	return res, nil
}

func canWrite(p string) bool {
	f, err := os.CreateTemp(p, ".wtest-*")
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	os.Remove(name)
	return true
}

// hasImagesQuick 只检查一层，用于在浏览器中标记可能包含图片的目录。
func hasImagesQuick(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	n := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if IsSupportedImage(e.Name()) {
			return true
		}
		n++
		if n > 400 {
			break
		}
	}
	return false
}

var imageExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".jpe": true, ".png": true,
	".tif": true, ".tiff": true, ".gif": true,
}

func IsSupportedImage(name string) bool {
	return imageExts[strings.ToLower(filepath.Ext(name))]
}
