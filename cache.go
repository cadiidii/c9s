package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// summaryCache remembers parsed SessionSummary values keyed by file path and
// validated by size+mtime, so a warm start only re-parses files that changed.
// It is a pure optimisation: a missing, corrupt or stale cache just means a
// normal parse. It is nil (disabled) unless enableSummaryCache is called, so
// tests always exercise the real parsers.
type summaryCache struct {
	mu      sync.Mutex
	path    string
	entries map[string]cacheEntry
	dirty   bool
}

type cacheEntry struct {
	Size    int64          `json:"size"`
	ModTime time.Time      `json:"mtime"`
	Summary SessionSummary `json:"summary"`
}

const cacheVersion = 1

var theCache *summaryCache

// enableSummaryCache turns the cache on, backed by the given file.
func enableSummaryCache(path string) {
	c := &summaryCache{path: path, entries: map[string]cacheEntry{}}
	if data, err := os.ReadFile(path); err == nil {
		var f struct {
			Version int                   `json:"version"`
			Entries map[string]cacheEntry `json:"entries"`
		}
		if json.Unmarshal(data, &f) == nil && f.Version == cacheVersion && f.Entries != nil {
			c.entries = f.Entries
		}
	}
	theCache = c
}

func defaultCachePath() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "c9s", "index.json")
}

func (c *summaryCache) get(path string, info os.FileInfo) (SessionSummary, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[path]
	if !ok || e.Size != info.Size() || !e.ModTime.Equal(info.ModTime()) {
		return SessionSummary{}, false
	}
	return e.Summary, true
}

func (c *summaryCache) put(path string, info os.FileInfo, s SessionSummary) {
	c.mu.Lock()
	c.entries[path] = cacheEntry{Size: info.Size(), ModTime: info.ModTime(), Summary: s}
	c.dirty = true
	c.mu.Unlock()
}

// flush writes the cache if it changed, dropping entries for files that no
// longer exist. Failure is ignored: the cache is best-effort.
func flushSummaryCache() {
	c := theCache
	if c == nil || c.path == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for p := range c.entries {
		if _, err := os.Stat(p); err != nil {
			delete(c.entries, p)
			c.dirty = true
		}
	}
	if !c.dirty {
		return
	}
	data, err := json.Marshal(struct {
		Version int                   `json:"version"`
		Entries map[string]cacheEntry `json:"entries"`
	}{cacheVersion, c.entries})
	if err != nil || os.MkdirAll(filepath.Dir(c.path), 0o755) != nil {
		return
	}
	tmp := c.path + ".tmp"
	if os.WriteFile(tmp, data, 0o644) == nil {
		_ = os.Rename(tmp, c.path)
	}
	c.dirty = false
}

type parsedSession struct {
	S   SessionSummary
	Err error
}

// parseFiles parses files with a bounded worker pool, consulting the cache,
// and returns results in input order.
func parseFiles(files []string, parse func(string) (SessionSummary, error)) []parsedSession {
	out := make([]parsedSession, len(files))
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				out[i] = parseOne(files[i], parse)
			}
		}()
	}
	for i := range files {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return out
}

func parseOne(path string, parse func(string) (SessionSummary, error)) parsedSession {
	c := theCache
	info, statErr := os.Stat(path)
	if c != nil && statErr == nil {
		if s, ok := c.get(path, info); ok {
			return parsedSession{S: s}
		}
	}
	s, err := parse(path)
	if c != nil && statErr == nil && err == nil {
		c.put(path, info, s)
	}
	return parsedSession{S: s, Err: err}
}
