// Package events carries server-sent events from the backend packages to SSE clients.
package events

import "sync"

// Event types.
const (
	TypeCompile = "compile"
	TypeFS      = "fs"
	TypeEngine  = "engine"
)

// Compile states. Engine events use the engine package's own state names.
const (
	StateQueued  = "queued"
	StateRunning = "running"
	StateDone    = "done"
	StateError   = "error"
)

// Counts summarises the log of a finished compile.
type Counts struct {
	Errors   int `json:"errors"`
	Warnings int `json:"warnings"`
	Infos    int `json:"infos"`
}

// Event is one SSE payload. Which fields are set depends on Type:
//   - compile: ProjectID, State, Phase, BuildID, LastGoodBuildID, DurationMs, Counts
//   - fs:      ProjectID, Paths (project-relative, forward slashes)
//   - engine:  State, Progress (0..1, nil when the size is unknown), Message
type Event struct {
	Type      string `json:"type"`
	ProjectID string `json:"projectId,omitempty"`
	State     string `json:"state,omitempty"`
	Phase     string `json:"phase,omitempty"`
	BuildID   string `json:"buildId,omitempty"`
	// LastGoodBuildID is the build GET .../pdf serves; empty until one is known.
	LastGoodBuildID string   `json:"lastGoodBuildId,omitempty"`
	DurationMs      int64    `json:"durationMs,omitempty"`
	Counts          *Counts  `json:"counts,omitempty"`
	Paths           []string `json:"paths,omitempty"`
	Progress        *float64 `json:"progress,omitempty"`
	Message         string   `json:"message,omitempty"`
}

// SubscriberBuffer is how many events a subscriber may lag behind before events are dropped for it.
const SubscriberBuffer = 64

// Bus fans events out to subscribers. Publish never blocks: a subscriber whose buffer is
// full misses the event, so a stalled browser tab cannot hold up the compile scheduler.
// The zero value is ready to use.
type Bus struct {
	mu   sync.RWMutex
	subs map[<-chan Event]chan Event
}

// Publish delivers e to every subscriber that has room for it.
func (b *Bus) Publish(e Event) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, ch := range b.subs {
		select {
		case ch <- e:
		default:
		}
	}
}

// Subscribe returns a channel that receives events published from now on.
// Call Unsubscribe with it when done; the channel is closed then.
func (b *Bus) Subscribe() <-chan Event {
	ch := make(chan Event, SubscriberBuffer)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.subs == nil {
		b.subs = make(map[<-chan Event]chan Event)
	}
	b.subs[ch] = ch
	return ch
}

// Unsubscribe removes and closes a channel returned by Subscribe. Unknown channels are ignored.
func (b *Bus) Unsubscribe(ch <-chan Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if c, ok := b.subs[ch]; ok {
		delete(b.subs, ch)
		close(c)
	}
}
