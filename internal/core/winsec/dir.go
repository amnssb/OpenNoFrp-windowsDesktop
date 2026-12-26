package winsec

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// EnsurePrivateDir 确保目录 path 存在；仅当该目录原本不存在、由本次调用新建时，
// 才通过 RestrictDir 收敛其权限，避免覆写已存在共享目录（如 /tmp、/etc/ssl
// 或共享数据盘目录）的原有权限或 NTFS ACL。
// 若目标路径是逃逸出父目录的符号链接或重解析点，则拒绝并报错。
func EnsurePrivateDir(path string) error {
	if path == "" {
		return fmt.Errorf("winsec: empty path")
	}
	clean := filepath.Clean(path)
	linfo, err := os.Lstat(clean)
	if err == nil {
		if linfo.Mode()&os.ModeSymlink != 0 {
			resolved, evalErr := filepath.EvalSymlinks(clean)
			if evalErr != nil {
				return fmt.Errorf("winsec: resolve symlink %s: %w", clean, evalErr)
			}
			within, checkErr := IsPathWithinDir(resolved, filepath.Dir(clean))
			if checkErr != nil {
				return fmt.Errorf("winsec: verify symlink %s: %w", clean, checkErr)
			}
			if !within {
				return fmt.Errorf("winsec: symlink/reparse point %s escapes parent directory", clean)
			}
		}
		info, statErr := os.Stat(clean)
		if statErr != nil {
			return fmt.Errorf("winsec: stat dir %s: %w", clean, statErr)
		}
		if !info.IsDir() {
			return fmt.Errorf("winsec: %s exists and is not a directory", clean)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("winsec: stat dir %s: %w", clean, err)
	}

	if err := os.MkdirAll(clean, 0o700); err != nil {
		return fmt.Errorf("winsec: create dir %s: %w", clean, err)
	}
	if err := RestrictDir(clean); err != nil {
		return err
	}
	return nil
}

// IsPathWithinDir checks whether targetPath resides within rootDir (or equals it),
// cleaning both paths, resolving symlinks/junctions down to the deepest existing ancestor
// (so non-existent leaf paths are also checked), and comparing case-insensitively on Windows.
func IsPathWithinDir(targetPath, rootDir string) (bool, error) {
	if strings.TrimSpace(targetPath) == "" || strings.TrimSpace(rootDir) == "" {
		return false, fmt.Errorf("winsec: empty path or root dir")
	}

	resolvedRoot, err := resolveWithNonExistentLeaf(rootDir)
	if err != nil {
		return false, fmt.Errorf("winsec: resolve root dir %s: %w", rootDir, err)
	}
	resolvedTarget, err := resolveWithNonExistentLeaf(targetPath)
	if err != nil {
		return false, fmt.Errorf("winsec: resolve target path %s: %w", targetPath, err)
	}

	if runtime.GOOS == "windows" {
		if !strings.EqualFold(filepath.VolumeName(resolvedRoot), filepath.VolumeName(resolvedTarget)) {
			return false, nil
		}
		resolvedRoot = strings.ToLower(resolvedRoot)
		resolvedTarget = strings.ToLower(resolvedTarget)
	}

	rel, err := filepath.Rel(resolvedRoot, resolvedTarget)
	if err != nil {
		return false, nil
	}
	if rel == "." {
		return true, nil
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false, nil
	}
	return true, nil
}

func resolveWithNonExistentLeaf(p string) (string, error) {
	abs, err := filepath.Abs(filepath.Clean(p))
	if err != nil {
		return "", err
	}

	var tail []string
	cur := abs
	for {
		if _, err := os.Lstat(cur); err == nil {
			resolved, evalErr := filepath.EvalSymlinks(cur)
			if evalErr != nil {
				return "", evalErr
			}
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return filepath.Clean(resolved), nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}

		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}
