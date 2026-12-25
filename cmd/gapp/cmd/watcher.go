package cmd

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// WatchGoFiles recursively watches .go files under dir and calls onChange after debouncing.
func WatchGoFiles(dir string, debounce time.Duration, onChange func()) (*fsnotify.Watcher, error) {
	return watchFiles(
		[]string{dir},
		nil,
		func(name string) bool { return strings.HasSuffix(name, ".go") },
		debounce,
		onChange,
	)
}

// WatchRustFiles recursively watches .rs files under dir/src and calls onChange after debouncing.
func WatchRustFiles(dir string, debounce time.Duration, onChange func()) (*fsnotify.Watcher, error) {
	return watchFiles(
		[]string{filepath.Join(dir, "src")},
		nil,
		func(name string) bool { return strings.HasSuffix(name, ".rs") },
		debounce,
		onChange,
	)
}

// WatchCodegenFiles watches .proto files in protoDir, .ts/.tsx files or directories in routesTargets, and configFile (e.g. gapp.json).
func WatchCodegenFiles(protoDir string, routesTargets []string, configFile string, debounce time.Duration, onChange func()) (*fsnotify.Watcher, error) {
	cleanProto := absClean(protoDir)
	var cleanRouteDirs []string
	var cleanRouteFiles []string
	recursiveDirs := make([]string, 0, 1+len(routesTargets))
	recursiveDirs = append(recursiveDirs, protoDir)
	var shallowDirs []string
	if configFile != "" {
		shallowDirs = append(shallowDirs, filepath.Dir(absClean(configFile)))
	}
	for _, rt := range routesTargets {
		if rt == "" {
			continue
		}
		clean := absClean(rt)
		isFile := strings.HasSuffix(clean, ".ts") || strings.HasSuffix(clean, ".tsx")
		if info, err := os.Stat(clean); err == nil {
			isFile = !info.IsDir()
		}
		if isFile {
			cleanRouteFiles = append(cleanRouteFiles, clean)
			shallowDirs = append(shallowDirs, filepath.Dir(clean))
		} else {
			cleanRouteDirs = append(cleanRouteDirs, clean)
			recursiveDirs = append(recursiveDirs, rt)
		}
	}
	cleanConfig := ""
	if configFile != "" {
		cleanConfig = absClean(configFile)
	}
	return watchFiles(
		recursiveDirs,
		shallowDirs,
		func(name string) bool {
			clean := absClean(name)
			if cleanConfig != "" && clean == cleanConfig {
				return true
			}
			if isUnderDir(clean, cleanProto) && strings.HasSuffix(clean, ".proto") {
				return true
			}
			for _, rf := range cleanRouteFiles {
				if clean == rf {
					return true
				}
			}
			if strings.HasSuffix(clean, ".ts") || strings.HasSuffix(clean, ".tsx") {
				for _, rd := range cleanRouteDirs {
					if isUnderDir(clean, rd) {
						return true
					}
				}
			}
			return false
		},
		debounce,
		onChange,
	)
}

func absClean(p string) string {
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return filepath.Clean(p)
}

func isUnderDir(path, dir string) bool {
	if dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func watchFiles(recursiveDirs, shallowDirs []string, match func(string) bool, debounce time.Duration, onChange func()) (*fsnotify.Watcher, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}

	cleanRecursive := make([]string, 0, len(recursiveDirs))
	for _, dir := range recursiveDirs {
		if dir != "" {
			cleanRecursive = append(cleanRecursive, absClean(dir))
		}
	}

	addRecursive := func(root string) error {
		if _, err := os.Stat(root); err != nil {
			return nil
		}
		return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return nil
			}
			name := d.Name()
			if (strings.HasPrefix(name, ".") && name != ".") || name == "vendor" || name == "node_modules" || name == "target" {
				return filepath.SkipDir
			}
			return watcher.Add(path)
		})
	}

	for _, dir := range recursiveDirs {
		if err := addRecursive(dir); err != nil {
			_ = watcher.Close()
			return nil, err
		}
	}
	for _, dir := range shallowDirs {
		if _, err := os.Stat(dir); err == nil {
			if err := watcher.Add(dir); err != nil {
				_ = watcher.Close()
				return nil, err
			}
		}
	}

	var mu sync.Mutex
	var timer *time.Timer
	closed := false

	go func() {
		defer func() {
			mu.Lock()
			closed = true
			if timer != nil {
				timer.Stop()
			}
			mu.Unlock()
		}()

		for {
			select {
			case event, ok := <-watcher.Events:
				if !ok {
					return
				}
				if event.Op&fsnotify.Create != 0 {
					if info, err := os.Stat(event.Name); err == nil && info.IsDir() {
						clean := absClean(event.Name)
						for _, root := range cleanRecursive {
							if isUnderDir(clean, root) {
								_ = addRecursive(event.Name)
								break
							}
						}
						continue
					}
				}
				if !match(event.Name) {
					continue
				}
				if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Remove|fsnotify.Rename) == 0 {
					continue
				}
				mu.Lock()
				if timer != nil {
					timer.Stop()
				}
				timer = time.AfterFunc(debounce, func() {
					mu.Lock()
					isClosed := closed
					mu.Unlock()
					if !isClosed {
						onChange()
					}
				})
				mu.Unlock()

			case _, ok := <-watcher.Errors:
				if !ok {
					return
				}
			}
		}
	}()

	return watcher, nil
}
