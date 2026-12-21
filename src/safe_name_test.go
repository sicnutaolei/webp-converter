package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// 合成的超长文件名：仅用于验证 UTF-8 rune 边界与长度上限，
// 不包含任何真实业务文件名。
func syntheticLongName() string {
	return strings.Repeat("日本語📁テスト用の長い名前_", 20) + ".jpg"
}

func TestSafeOutputNameLong(t *testing.T) {
	name := safeOutputName(t.TempDir(), syntheticLongName())
	if len([]byte(name)) > maxOutputNameBytes {
		t.Fatalf("输出名 %d 字节，超过 %d: %q", len([]byte(name)), maxOutputNameBytes, name)
	}
	if !strings.HasSuffix(name, ".webp") {
		t.Fatalf("输出名缺少 .webp 后缀: %q", name)
	}
	if !utf8.ValidString(name) {
		t.Fatalf("输出名不是合法 UTF-8: %q", name)
	}
	if !strings.HasPrefix(name, "webpconv_") {
		t.Fatalf("超长名应使用 hash 前缀形式: %q", name)
	}
}

func TestSafeOutputNameShortUnchanged(t *testing.T) {
	got := safeOutputName(t.TempDir(), "a.jpg")
	if got != "a.webp" {
		t.Fatalf("短文件名应原样转换，得到 %q", got)
	}
}

func TestSafeOutputNameCollision(t *testing.T) {
	dir := t.TempDir()
	original := syntheticLongName()
	first := safeOutputName(dir, original)
	if err := os.WriteFile(filepath.Join(dir, first), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	second := safeOutputName(dir, original)
	if first == second {
		t.Fatalf("目标已存在时应换名，两次均为 %q", first)
	}
	if len([]byte(second)) > maxOutputNameBytes {
		t.Fatalf("冲突处理后 %d 字节，超过 %d", len([]byte(second)), maxOutputNameBytes)
	}
	if !utf8.ValidString(second) || !strings.HasSuffix(second, ".webp") {
		t.Fatalf("冲突处理后文件名非法: %q", second)
	}
}

func TestTruncateUTF8RuneBoundary(t *testing.T) {
	// 4 字节 emoji 不能被切断。
	got := truncateUTF8("あ📁い", 4)
	if got != "あ" {
		t.Fatalf("应在 rune 边界截断，得到 %q", got)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("截断结果非法 UTF-8: %q", got)
	}
}
