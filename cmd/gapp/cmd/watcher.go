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
		func(name string) bool { return strings.HasSuffix(name, ".go") },
		debounce,
		onChange,
	)
}

// WatchRustFiles recursively watches .rs files under dir/src and calls onChange after debouncing.
func WatchRustFiles(dir string, debounce time.Duration, onChange func()) (*fsnotify.Watcher, error) {
	return watchFiles(
		[]string{filepath.Join(dir, "src")},
		func(name string) bool { return strings.HasSuffix(name, ".rs") },
		debounce,
		onChange,
	)
}

// WatchCodegenFiles recursively watches .proto files in protoDir and .ts/.tsx files in routesDir.
func WatchCodegenFiles(protoDir, routesDir string, debounce time.Duration, onChange func()) (*fsnotify.Watcher, error) {
	return watchFiles(
		[]string{protoDir, routesDir},
		func(name string) bool {
			return strings.HasSuffix(name, ".proto") ||
				strings.HasSuffix(name, ".ts") ||
				strings.HasSuffix(name, ".tsx")
		},
		debounce,
		onChange,
	)
}

func watchFiles(dirs []string, match func(string) bool, debounce time.Duration, onChange func()) (*fsnotify.Watcher, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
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

	for _, dir := range dirs {
		if err := addRecursive(dir); err != nil {
			_ = watcher.Close()
			return nil, err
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
						_ = addRecursive(event.Name)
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
