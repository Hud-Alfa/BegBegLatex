package events

import (
	"encoding/json"
	"sync"
	"testing"
)

func TestFanOut(t *testing.T) {
	var b Bus
	a, c := b.Subscribe(), b.Subscribe()
	b.Publish(Event{Type: TypeFS, ProjectID: "p1", Paths: []string{"main.tex"}})
	for _, ch := range []<-chan Event{a, c} {
		if e := <-ch; e.ProjectID != "p1" || e.Paths[0] != "main.tex" {
			t.Fatalf("unexpected event %+v", e)
		}
	}
}

func TestSlowSubscriberDoesNotBlock(t *testing.T) {
	var b Bus
	slow := b.Subscribe()
	// Nobody reads: Publish must still return and keep only what fits in the buffer.
	for range SubscriberBuffer * 2 {
		b.Publish(Event{Type: TypeCompile})
	}
	if len(slow) != SubscriberBuffer {
		t.Fatalf("slow subscriber has %d events, want %d", len(slow), SubscriberBuffer)
	}
}

func TestUnsubscribeClosesAndStopsDelivery(t *testing.T) {
	var b Bus
	ch := b.Subscribe()
	b.Unsubscribe(ch)
	if _, ok := <-ch; ok {
		t.Fatal("channel not closed")
	}
	b.Unsubscribe(ch) // second call is a no-op
	b.Publish(Event{Type: TypeFS})
}

func TestConcurrentUse(t *testing.T) {
	var b Bus
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			ch := b.Subscribe()
			b.Publish(Event{Type: TypeFS})
			b.Unsubscribe(ch)
		})
	}
	wg.Wait()
}

func TestJSONShape(t *testing.T) {
	p := 0.0
	data, _ := json.Marshal(Event{Type: TypeEngine, State: "downloading", Progress: &p})
	if string(data) != `{"type":"engine","state":"downloading","progress":0}` {
		t.Fatalf("got %s", data)
	}
	data, _ = json.Marshal(Event{Type: TypeCompile, ProjectID: "x", State: StateDone, Phase: "full", BuildID: "b1", DurationMs: 12, Counts: &Counts{Errors: 1}})
	want := `{"type":"compile","projectId":"x","state":"done","phase":"full","buildId":"b1","durationMs":12,"counts":{"errors":1,"warnings":0,"infos":0}}`
	if string(data) != want {
		t.Fatalf("got %s", data)
	}
}
