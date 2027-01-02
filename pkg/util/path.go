// Package util provides common utility functions
// Package util 提供通用工具函数
package util

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
)

// ApplyDefaultFolder applies default folder prefix
// ApplyDefaultFolder 应用默认文件夹前缀
// When path does not contain "/" and defaultFolder is not empty, add defaultFolder as prefix to path
// 当 path 不包含 "/" 且 defaultFolder 非空时，将 defaultFolder 作为前缀添加到 path
// Example: ApplyDefaultFolder("note.md", "inbox") => "inbox/note.md"
// 例如: ApplyDefaultFolder("note.md", "inbox") => "inbox/note.md"
//
//	ApplyDefaultFolder("folder/note.md", "inbox") => "folder/note.md" (unchanged)
//	ApplyDefaultFolder("folder/note.md", "inbox") => "folder/note.md" (不变)
//	ApplyDefaultFolder("note.md", "") => "note.md" (unchanged)
//	ApplyDefaultFolder("note.md", "") => "note.md" (不变)
func ApplyDefaultFolder(path, defaultFolder string) string {
	if defaultFolder == "" || strings.Contains(path, "/") {
		return path
	}
	return strings.TrimSuffix(defaultFolder, "/") + "/" + path
}

// GeneratePathVariations generates all suffix variations of a path for backlink matching.
// Given "projects/test-backlinks/folder-a/note.md", returns:
// ["note", "folder-a/note", "test-backlinks/folder-a/note", "projects/test-backlinks/folder-a/note"]
// This allows matching links like [[note]], [[folder-a/note]], etc.
// GeneratePathVariations 生成路径的所有后缀变体，用于反向链接匹配。
// 给定 "projects/test-backlinks/folder-a/note.md"，返回：
// ["note", "folder-a/note", "test-backlinks/folder-a/note", "projects/test-backlinks/folder-a/note"]
// 这允许匹配类似 [[note]], [[folder-a/note]] 等链接。
func GeneratePathVariations(path string) []string {
	// Strip .md extension if present
	path = strings.TrimSuffix(path, ".md")

	if path == "" {
		return nil
	}

	parts := strings.Split(path, "/")
	if len(parts) == 0 {
		return nil
	}

	// Build progressively longer suffixes from right to left
	variations := make([]string, 0, len(parts))
	for i := len(parts) - 1; i >= 0; i-- {
		suffix := strings.Join(parts[i:], "/")
		variations = append(variations, suffix)
	}

	return variations
}

// ValidateSafeRelPath checks whether rel is a safe relative POSIX-style path without traversal.
// It rejects empty paths, null bytes, backslashes, leading slashes, Windows volume prefixes,
// standalone ".", and any ".." path segment, while allowing legitimate filenames like "foo..bar.md"
// or "100%完成.md".
// ValidateSafeRelPath 检查 rel 是否为安全的相对路径（无目录穿越）。
// 会拒绝空路径、空字节、反斜杠、前导斜杠、Windows 盘符前缀、单独的 "." 以及任意 ".." 路径段，
// 同时允许诸如 "foo..bar.md" 或 "100%完成.md" 等合法文件名。
func ValidateSafeRelPath(rel string) bool {
	if rel == "" || strings.ContainsRune(rel, '\x00') {
		return false
	}
	// Reject backslashes on all platforms to prevent Windows-style traversal.
	// 在所有平台上都拒绝反斜杠，防止 Windows 风格的路径穿越。
	if strings.ContainsRune(rel, '\\') {
		return false
	}
	// VolumeName follows the host OS. A path can later be synced to Windows.
	hasDrive := len(rel) >= 2 && rel[1] == ':' && ((rel[0] >= 'a' && rel[0] <= 'z') || (rel[0] >= 'A' && rel[0] <= 'Z'))
	if hasDrive || strings.HasPrefix(rel, "/") || filepath.VolumeName(rel) != "" {
		return false
	}
	// Reject any ".." segment before cleaning so inputs like "a/../b" or "../x" are rejected explicitly.
	// 在清理前拒绝任何 ".." 路径段，显式拦截 "a/../b" 或 "../x" 等输入。
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".." {
			return false
		}
	}
	cleaned := path.Clean(rel)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "/") {
		return false
	}
	return true
}

// ValidateVaultName checks whether a vault name is safe and contains no path separators or traversal elements.
// ValidateVaultName 检查笔记库名称是否安全，不允许包含路径分隔符或目录穿越元素。
func ValidateVaultName(name string) bool {
	if strings.TrimSpace(name) == "" || strings.ContainsRune(name, '\x00') {
		return false
	}
	if name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return false
	}
	if filepath.VolumeName(name) != "" {
		return false
	}
	return true
}

// SafeJoin resolves rel strictly beneath baseDir, defending against path traversal and symlink escapes.
// SafeJoin 将 rel 严格解析在 baseDir 目录之内，防止路径穿越和符号链接逃逸。
func SafeJoin(baseDir, rel string) (string, error) {
	if strings.TrimSpace(baseDir) == "" {
		return "", errors.New("base directory cannot be empty")
	}
	if !ValidateSafeRelPath(rel) {
		return "", fmt.Errorf("unsafe relative path: %q", rel)
	}

	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", fmt.Errorf("resolve base directory: %w", err)
	}
	cleanedRel := path.Clean(rel)
	absTarget, err := filepath.Abs(filepath.Join(absBase, filepath.FromSlash(cleanedRel)))
	if err != nil {
		return "", fmt.Errorf("resolve target path: %w", err)
	}

	if !isWithinBase(absBase, absTarget) {
		return "", fmt.Errorf("path %q escapes base directory", rel)
	}

	// Resolve symlinks on nearest existing ancestors to prevent symlink escape.
	// 解析最近已存在祖先目录的符号链接，防止通过符号链接逃逸出基准目录。
	realBase, err := evalExistingAncestor(absBase)
	if err != nil {
		return "", fmt.Errorf("resolve base symlinks: %w", err)
	}
	realTargetAncestor, err := evalExistingAncestor(absTarget)
	if err != nil {
		return "", fmt.Errorf("resolve target symlinks: %w", err)
	}
	if realTargetAncestor != realBase && !isWithinBase(realBase, realTargetAncestor) {
		return "", fmt.Errorf("path %q escapes base directory via symlink", rel)
	}

	return absTarget, nil
}

// isWithinBase checks whether target is strictly inside baseDir (excluding baseDir itself).
// isWithinBase 检查 target 是否严格位于 baseDir 内部（不包含 baseDir 本身）。
func isWithinBase(baseDir, target string) bool {
	relCheck, err := filepath.Rel(baseDir, target)
	if err != nil {
		return false
	}
	if relCheck == "." || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

// evalExistingAncestor walks up path p until an existing filesystem entry is found,
// resolves symlinks on that entry, and re-attaches the non-existing suffix.
// evalExistingAncestor 沿路径 p 向上查找最近存在的目录/文件，解析其符号链接后再拼回未创建的后缀。
func evalExistingAncestor(p string) (string, error) {
	cur := filepath.Clean(p)
	var tail []string
	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return resolved, nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return cur, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

// SanitizeFilenameComponent sanitizes a string so it is safe to embed as part of a single filename.
// SanitizeFilenameComponent 清洗字符串，使其可安全地作为单个文件名的一部分使用。
func SanitizeFilenameComponent(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		if r == '/' || r == '\\' || r == '\x00' || unicode.IsControl(r) {
			b.WriteByte('_')
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.ReplaceAll(b.String(), "..", "_")
	cleaned = strings.Trim(cleaned, "._ ")
	if cleaned == "" {
		return "unnamed"
	}
	return cleaned
}

// systemJunkFileNames lists file names commonly generated by macOS and Windows. Matching is
// by name only: a user file that happens to share one of these names is treated the same way.
// systemJunkFileNames 列出 macOS 与 Windows 常见的自动生成文件名。只按名字匹配：
// 用户自己创建的同名文件会被同等对待。
var systemJunkFileNames = map[string]struct{}{
	".ds_store":   {}, // macOS Finder
	"thumbs.db":   {}, // Windows Explorer thumbnail cache
	"desktop.ini": {}, // Windows folder settings
}

// IsSystemJunkFile reports whether path points at an OS-generated junk file:
// .DS_Store, Thumbs.db, desktop.ini (whole-name, case-insensitive) or an
// AppleDouble "._*" companion. Only the final segment is examined, so junk
// names used as directory components (e.g. "Thumbs.db/notes.md") do not match
// and directories themselves are never classified by this helper. Normal
// hidden files such as ".gitignore" or ".obsidian/x.json" are not junk, and a
// name merely containing "._" (e.g. "my._notes.md") is not an AppleDouble file.
// The check is purely name-based: a user file with one of these names matches too.
// IsSystemJunkFile 判断路径是否指向系统垃圾文件：.DS_Store、Thumbs.db、
// desktop.ini（整段、大小写不敏感）或 macOS AppleDouble 的 "._*" 伴随文件。
// 只检查最后一段，因此垃圾名出现在目录部分（如 "Thumbs.db/notes.md"）不算，
// 该函数也不对目录本身做分类。".gitignore"、".obsidian/x.json" 等正常隐藏文件
// 不是垃圾文件；只是含有 "._" 字样的文件名（如 "my._notes.md"）也不算。
// 判定只看名字：用户自己创建的同名文件同样会被匹配。
func IsSystemJunkFile(path string) bool {
	if path == "" {
		return false
	}
	seg := path
	if i := strings.LastIndexAny(seg, `/\`); i >= 0 {
		seg = seg[i+1:]
	}
	if seg == "" {
		return false
	}
	if strings.HasPrefix(seg, "._") {
		return true
	}
	_, ok := systemJunkFileNames[strings.ToLower(seg)]
	return ok
}

// ValidatePath checks if a path is safe (no directory traversal).
// Returns true if the path is valid, false if it contains "..", is absolute, or contains null bytes.
// ValidatePath 检查路径是否安全（无目录遍历）。
// 如果路径有效则返回 true，如果包含 ".."、是绝对路径或包含空字节则返回 false。
func ValidatePath(p string) bool {
	if !ValidateSafeRelPath(p) {
		return false
	}
	if decoded, err := url.PathUnescape(p); err == nil && decoded != p {
		if !ValidateSafeRelPath(decoded) {
			return false
		}
	}
	return true
}

// NormalizePath normalizes path for cross-platform compatibility.
// Converts backslashes to forward slashes and cleans the path.
// NormalizePath 规范化路径以实现跨平台兼容性。
// 将反斜杠转换为正斜杠并清理路径。
func NormalizePath(path string) string {
	path = strings.ReplaceAll(path, "\\", "/")
	path = filepath.Clean(path)
	if strings.HasSuffix(path, "/") && len(path) > 1 {
		path = strings.TrimSuffix(path, "/")
	}
	return path
}

// CopyFile copies a file from src to dst
// CopyFile 将文件从 src 复制到 dst
func CopyFile(src, dst string) error {
	source, err := os.Open(src)
	if err != nil {
		return err
	}
	defer source.Close()

	destination, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer destination.Close()

	_, err = io.Copy(destination, source)
	return err
}

// MoveFile moves a file from src to dst, supporting cross-device move.
// MoveFile 将文件从 src 移动到 dst，支持跨设备移动。
func MoveFile(src, dst string) error {
	// Try rename first
	// 先尝试重命名
	err := os.Rename(src, dst)
	if err == nil {
		return nil
	}

	// Check if the error is "invalid cross-device link" (EXDEV)
	// On Windows, this might also show up differently or Rename might fail cross-vol
	// We fallback to Copy + Remove for any error to be safe, or we can check error string
	// On Linux, EXDEV error message contains "invalid cross-device link"
	if strings.Contains(err.Error(), "invalid cross-device link") ||
		strings.Contains(strings.ToLower(err.Error()), "cross-device") {
		// Copy file content
		if copyErr := CopyFile(src, dst); copyErr != nil {
			return copyErr
		}
		// Remove source file
		return os.Remove(src)
	}

	return err
}
