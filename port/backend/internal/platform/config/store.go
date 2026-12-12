package config

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Store holds the current Config. Readers call Current and get a
// consistent snapshot. Watch replaces the snapshot when a config file changes.
type Store struct {
	root string
	opt  LoadOptions
	cur  atomic.Pointer[Config]
	log  *slog.Logger

	mu       sync.Mutex
	onChange []func(old, cur *Config)
}

// NewStore loads the config once. It fails if the first load fails.
func NewStore(root string, opt LoadOptions, log *slog.Logger) (*Store, error) {
	c, err := Load(root, opt)
	if err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.Default()
	}
	s := &Store{root: root, opt: opt, log: log}
	s.cur.Store(c)
	return s, nil
}

// Current returns the current config. It never returns nil.
func (s *Store) Current() *Config { return s.cur.Load() }

// OnChange adds a function that Reload calls after a new config is stored.
func (s *Store) OnChange(fn func(old, cur *Config)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onChange = append(s.onChange, fn)
}

// Reload loads the config again. On error the current config stays, as a
// half-written local.php must not take the service down.
func (s *Store) Reload() error {
	c, err := Load(s.root, s.opt)
	if err != nil {
		return err
	}
	old := s.cur.Swap(c)
	s.mu.Lock()
	fns := append([]func(*Config, *Config){}, s.onChange...)
	s.mu.Unlock()
	for _, fn := range fns {
		fn(old, c)
	}
	return nil
}

// watchedFiles are the files whose change can change the config: the
// local config files, paths_local.php and the .env files.
func (s *Store) watchedFiles() []string {
	c := s.Current()
	files := c.Paths.WatchFiles()
	base := filepath.Join(c.Paths.ProjectRoot, ".env")
	files = append(files, base, base+".local", base+".local.php", base+"."+c.AppEnv, base+"."+c.AppEnv+".local")
	return files
}

// Debounce is the quiet time after the last file event before a reload.
// Editors and PHP's file_put_contents write in more than one step.
const Debounce = 250 * time.Millisecond

// Watch reloads the config when a watched file changes, until ctx ends.
// It watches the parent dirs, so it sees files that are created, replaced
// by rename, or deleted. When fsnotify is not available it polls every
// pollEvery (0 gives 2s).
func (s *Store) Watch(ctx context.Context, pollEvery time.Duration) {
	if pollEvery <= 0 {
		pollEvery = 2 * time.Second
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		s.log.Warn("config: fsnotify is not available, polling", "err", err)
		s.poll(ctx, pollEvery)
		return
	}
	defer func() { _ = w.Close() }()

	watched := map[string]bool{}
	addDirs := func() {
		for _, f := range s.watchedFiles() {
			d := filepath.Dir(f)
			if watched[d] {
				continue
			}
			if err := w.Add(d); err == nil {
				watched[d] = true
			}
		}
	}
	addDirs()
	if len(watched) == 0 {
		s.log.Warn("config: no config dir can be watched, polling")
		s.poll(ctx, pollEvery)
		return
	}

	var timer *time.Timer
	var fire <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-w.Events:
			if !ok {
				return
			}
			if !s.isWatched(ev.Name) {
				continue
			}
			if timer == nil {
				timer = time.NewTimer(Debounce)
			} else {
				timer.Reset(Debounce)
			}
			fire = timer.C
		case err, ok := <-w.Errors:
			if !ok {
				return
			}
			s.log.Warn("config: watch error", "err", err)
		case <-fire:
			fire = nil
			s.reloadAndLog()
			addDirs() // a new paths_local.php can move local.php
		}
	}
}

func (s *Store) isWatched(name string) bool {
	name = filepath.Clean(name)
	for _, f := range s.watchedFiles() {
		if filepath.Clean(f) == name {
			return true
		}
	}
	return false
}

func (s *Store) reloadAndLog() {
	if err := s.Reload(); err != nil {
		s.log.Error("config: reload failed, the previous config stays", "err", err)
		return
	}
	s.log.Info("config: reloaded", "local_config", s.Current().Paths.LocalConfig)
}

type fileStamp struct {
	exists bool
	size   int64
	mod    time.Time
}

func (s *Store) stamps() map[string]fileStamp {
	out := map[string]fileStamp{}
	for _, f := range s.watchedFiles() {
		if st, err := os.Stat(f); err == nil {
			out[f] = fileStamp{true, st.Size(), st.ModTime()}
		} else {
			out[f] = fileStamp{}
		}
	}
	return out
}

func (s *Store) poll(ctx context.Context, every time.Duration) {
	last := s.stamps()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			now := s.stamps()
			changed := len(now) != len(last)
			for k, v := range now {
				if last[k] != v {
					changed = true
				}
			}
			if changed {
				s.reloadAndLog()
				now = s.stamps()
			}
			last = now
		}
	}
}
