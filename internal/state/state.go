/*
 * Copyright (c) 2026 Daniel Bergløv
 *
 * Permission is hereby granted, free of charge, to any person obtaining a copy
 * of this software and associated documentation files (the "Software"), to deal
 * in the Software without restriction, including without limitation the rights
 * to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
 * copies of the Software, and to permit persons to whom the Software is
 * furnished to do so, subject to the following conditions:
 *
 * The above copyright notice and this permission notice shall be included in all
 * copies or substantial portions of the Software.
 *
 * THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
 * IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
 * FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
 * AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
 * LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
 * OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
 * SOFTWARE.
 */

// Provides the volatile Statewatch state machine.
package state

import (
	"errors"
	"sort"
	"sync"
	"time"
)

// A snapshot of a named state, suitable for JSON and D-Bus transport.
// All timestamps are Unix milliseconds. A zero Expires value means no timeout.
type Entry struct {
	ID             string `json:"id"`
	State          string `json:"state"`
	Title          string `json:"title"`
	Message        string `json:"message"`
	Created        int64  `json:"created"`
	Updated        int64  `json:"updated"`
	Changed        int64  `json:"changed"`
	Expires        int64  `json:"expires"`
	DeleteOnExpiry bool   `json:"delete_on_expiry"`
}

// Describes a StateChanged, Removed, or Announcement notification.
// Entry holds the event snapshot, Previous is the prior state, and Reason identifies
// the action. At is the event time in Unix milliseconds.
type Event struct {
	Kind     string
	Entry    Entry
	Previous string
	Reason   string
	At       int64
}

// Stores volatile states and delivers ordered transition events.
// Create it with New. Its methods are safe for concurrent use.
// Event callbacks must not call back into the engine.
type Engine struct {
	mu      sync.Mutex
	entries map[string]Entry
	emit    func(Event)
}

// Returns an empty engine with optional synchronous event delivery.
// Pass nil to discard events. The callback must not call back into the engine.
func New(emit func(Event)) *Engine {
	return &Engine{entries: make(map[string]Entry), emit: emit}
}

// Reports whether state is healthy, notify, warning, or critical.
func Valid(state string) bool {
	switch state {
	case "healthy", "notify", "warning", "critical":
		return true

	default:
		return false
	}
}

// Delivers an event to the configured callback, if any.
// Call while holding the engine lock, with now expressed in Unix milliseconds.
func (e *Engine) send(kind string, entry Entry, previous, reason string, now int64) {
	if e.emit != nil {
		e.emit(Event{kind, entry, previous, reason, now})
	}
}

// Creates or refreshes id with the supplied state, title, and message.
// A zero ttl clears expiry. A positive ttl schedules recovery, or deletion when
// remove is true. New entries and state transitions emit StateChanged.
// It returns an error for an empty id, an invalid state, or a negative ttl.
func (e *Engine) Set(id, state, title, message string, ttl time.Duration, remove bool) error {
	return e.SetWithOptions(id, state, title, message, ttl, remove, false)
}

// SetWithOptions behaves like Set, but can suppress a new healthy entry notification.
// Suppression applies only to this call; storage and later transitions are unchanged.
func (e *Engine) SetWithOptions(id, state, title, message string, ttl time.Duration, remove, suppressInitial bool) error {
	if id == "" {
		return errors.New("id must not be empty")

	} else if !Valid(state) {
		return errors.New("state must be healthy, notify, warning, or critical")

	} else if ttl < 0 {
		return errors.New("timeout must not be negative")
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	now := time.Now().UnixMilli()
	old, exists := e.entries[id]
	entry := Entry{ID: id, State: state, Title: title, Message: message, Created: now, Updated: now, Changed: now, DeleteOnExpiry: remove}
	if exists {
		entry.Created = old.Created
		entry.Changed = old.Changed
	}

	if ttl > 0 {
		entry.Expires = time.Now().Add(ttl).UnixMilli()
	}

	if !exists || old.State != state {
		entry.Changed = now
	}

	e.entries[id] = entry
	if (!exists || old.State != state) && !(suppressInitial && !exists && state == "healthy") {
		e.send("StateChanged", entry, old.State, "set", now)
	}

	return nil
}

// Clears expiry and replaces the title and message of an existing entry.
// Pass remove to delete it and emit Removed. Otherwise it becomes healthy and
// emits StateChanged only on a transition. An unknown id returns an error.
func (e *Engine) Reset(id, title, message string, remove bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	entry, exists := e.entries[id]
	if !exists {
		return errors.New("unknown id: " + id)
	}

	previous := entry.State
	now := time.Now().UnixMilli()
	entry.Title, entry.Message = title, message
	entry.Updated = now
	entry.Expires, entry.DeleteOnExpiry = 0, false

	if remove {
		delete(e.entries, id)
		e.send("Removed", entry, previous, "reset", now)

	} else {
		entry.State = "healthy"
		if previous != entry.State {
			entry.Changed = now
		}

		e.entries[id] = entry
		if previous != entry.State {
			e.send("StateChanged", entry, previous, "reset", now)
		}
	}

	return nil
}

// Emits an Announcement without storing or changing an entry.
// Supply a nonempty id and a valid state. Invalid input returns an error.
func (e *Engine) Announce(id, state, title, message string) error {
	if id == "" || !Valid(state) {
		return errors.New("announcement requires an id and valid state")
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	now := time.Now().UnixMilli()
	e.send("Announcement", Entry{ID: id, State: state, Title: title, Message: message}, "", "announce", now)

	return nil
}

// Returns a snapshot of id, or a zero Entry and an error if it is unknown.
func (e *Engine) Info(id string) (Entry, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	entry, exists := e.entries[id]
	if !exists {
		return Entry{}, errors.New("unknown id: " + id)
	}

	return entry, nil
}

// Returns snapshots of all entries sorted by ID, including healthy entries.
// An empty engine returns an empty slice.
func (e *Engine) List() []Entry {
	e.mu.Lock()
	defer e.mu.Unlock()

	entries := make([]Entry, 0, len(e.entries))
	for _, entry := range e.entries {
		entries = append(entries, entry)
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })

	return entries
}

// Applies timeouts due at or before now. Call periodically to enable expiry.
// Expired entries recover to healthy or are deleted according to DeleteOnExpiry.
// Transitions emit StateChanged and deletions emit Removed with reason expired.
func (e *Engine) Expire(now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()

	for id, entry := range e.entries {
		if entry.Expires == 0 || entry.Expires > now.UnixMilli() {
			continue
		}

		previous := entry.State
		entry.Expires = 0
		entry.Updated = now.UnixMilli()
		if entry.DeleteOnExpiry {
			delete(e.entries, id)
			e.send("Removed", entry, previous, "expired", now.UnixMilli())

		} else {
			entry.State = "healthy"
			if previous != "healthy" {
				entry.Changed = now.UnixMilli()
			}

			e.entries[id] = entry
			if previous != "healthy" {
				e.send("StateChanged", entry, previous, "expired", now.UnixMilli())
			}
		}
	}
}
