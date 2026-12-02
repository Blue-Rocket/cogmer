package main

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// usageLimit is at most `most` uses of one key within `window`.
type usageLimit struct {
	window time.Duration
	most   int
}

// usageLog counts uses of each key, such as a token or a passkey's credential, and keeps the
// count in a file of the state directory, so that a machine that stops and starts again, as a
// hosted machine does whenever nothing needs it, carries on counting where it left off. A
// count kept only in memory would start from nothing at each start, and a limit it enforced
// would hold only between stops.
type usageLog struct {
	mu     sync.Mutex
	uses   map[string][]time.Time
	loaded bool
}

// usageLogMax bounds the keys a file holds, so that a stream of keys nobody has used before
// cannot grow it without end: once it is reached, the keys used longest ago are dropped.
const usageLogMax = 1024

func (u *usageLog) loadLocked(path string) {
	if u.loaded {
		return
	}
	u.loaded = true
	u.uses = map[string][]time.Time{}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("usage: %s could not be read, and counting starts again: %v", filepath.Base(path), err)
		}
		return
	}
	if err := json.Unmarshal(raw, &u.uses); err != nil {
		log.Printf("usage: %s does not read, and counting starts again: %v", filepath.Base(path), err)
		u.uses = map[string][]time.Time{}
	}
}

func (u *usageLog) saveLocked(path string) {
	if len(u.uses) > usageLogMax {
		type keyLast struct {
			key  string
			last time.Time
		}
		var all []keyLast
		for k, ts := range u.uses {
			all = append(all, keyLast{k, ts[len(ts)-1]})
		}
		for len(u.uses) > usageLogMax {
			oldest := 0
			for i := range all {
				if all[i].last.Before(all[oldest].last) {
					oldest = i
				}
			}
			delete(u.uses, all[oldest].key)
			all = append(all[:oldest], all[oldest+1:]...)
		}
	}
	raw, err := json.Marshal(u.uses)
	if err == nil {
		err = ensureDir(filepath.Dir(path))
	}
	if err == nil {
		err = writeSynced(path+".tmp", raw)
	}
	if err == nil {
		err = os.Rename(path+".tmp", path)
	}
	if err != nil {
		log.Printf("usage: %s could not be written, and the count holds only until this daemon stops: %v", filepath.Base(path), err)
	}
}

// take counts a use of key at now, in the count kept at path, when every limit has room for it,
// and reports whether it did. A use over a limit is not counted, so that refused attempts do not
// extend the wait.
func (u *usageLog) take(path, key string, now time.Time, limits ...usageLimit) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.loadLocked(path)
	var longest time.Duration
	for _, l := range limits {
		longest = max(longest, l.window)
	}
	var kept []time.Time
	for _, t := range u.uses[key] {
		if now.Sub(t) < longest && !t.After(now.Add(time.Minute)) {
			kept = append(kept, t)
		}
	}
	for _, l := range limits {
		n := 0
		for _, t := range kept {
			if now.Sub(t) < l.window {
				n++
			}
		}
		if n >= l.most {
			return false
		}
	}
	u.uses[key] = append(kept, now)
	u.saveLocked(path)
	return true
}

// last is when key was last counted in the count kept at path, or the zero time.
func (u *usageLog) last(path, key string) time.Time {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.loadLocked(path)
	if ts := u.uses[key]; len(ts) > 0 {
		return ts[len(ts)-1]
	}
	return time.Time{}
}
