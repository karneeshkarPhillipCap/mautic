package events

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
)

type Saved struct{ ID int }
type Deleted struct{ ID int }

func TestDispatchOrder(t *testing.T) {
	b := New()
	var got []string
	add := func(owner string, prio int) {
		if err := Subscribe(b, owner, prio, func(_ context.Context, e Saved) error {
			got = append(got, owner)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	add("low", -10)
	add("first0", 0)
	add("high", 100)
	add("second0", 0)
	add("mid", 50)
	add("third0", 0)
	if err := Dispatch(context.Background(), b, Saved{1}); err != nil {
		t.Fatal(err)
	}
	want := []string{"high", "mid", "first0", "second0", "third0", "low"}
	if !slices.Equal(got, want) {
		t.Errorf("order %v, want %v", got, want)
	}
	var owners []string
	for _, s := range Subscribers[Saved](b) {
		owners = append(owners, s.Owner)
	}
	if !slices.Equal(owners, want) {
		t.Errorf("Subscribers %v", owners)
	}
}

func TestDispatchTypes(t *testing.T) {
	b := New()
	var saved, deleted int
	_ = Subscribe(b, "m", 0, func(_ context.Context, e Saved) error { saved += e.ID; return nil })
	_ = Subscribe(b, "m", 0, func(_ context.Context, e Deleted) error { deleted += e.ID; return nil })
	_ = Subscribe(b, "m", 0, func(_ context.Context, e *Saved) error { e.ID = 99; return nil })
	_ = Dispatch(context.Background(), b, Saved{2})
	_ = Dispatch(context.Background(), b, Deleted{5})
	p := &Saved{1}
	_ = Dispatch(context.Background(), b, p)
	if saved != 2 || deleted != 5 || p.ID != 99 {
		t.Errorf("saved=%d deleted=%d p=%d", saved, deleted, p.ID)
	}
	if err := Dispatch(context.Background(), b, 42); err != nil {
		t.Errorf("no subscribers: %v", err)
	}
}

func TestDispatchStop(t *testing.T) {
	b := New()
	var got []string
	boom := errors.New("boom")
	_ = Subscribe(b, "a", 2, func(context.Context, Saved) error { got = append(got, "a"); return ErrStopPropagation })
	_ = Subscribe(b, "b", 1, func(context.Context, Saved) error { got = append(got, "b"); return nil })
	if err := Dispatch(context.Background(), b, Saved{}); err != nil || !slices.Equal(got, []string{"a"}) {
		t.Errorf("stop: err=%v got=%v", err, got)
	}

	b = New()
	got = nil
	_ = Subscribe(b, "a", 2, func(context.Context, Deleted) error { got = append(got, "a"); return boom })
	_ = Subscribe(b, "b", 1, func(context.Context, Deleted) error { got = append(got, "b"); return nil })
	err := Dispatch(context.Background(), b, Deleted{})
	if !errors.Is(err, boom) || !slices.Equal(got, []string{"a"}) || err.Error() != `event events.Deleted, subscriber from "a": boom` {
		t.Errorf("error: %v got=%v", err, got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Dispatch(ctx, b, Deleted{}); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled ctx: %v", err)
	}
}

func TestFreezeAndNil(t *testing.T) {
	b := New()
	if err := Subscribe[Saved](b, "m", 0, nil); err == nil {
		t.Error("nil subscriber must fail")
	}
	b.Freeze()
	if err := Subscribe(b, "m", 0, func(context.Context, Saved) error { return nil }); err == nil {
		t.Error("subscribe after Freeze must fail")
	}
}

// TestConcurrentDispatch runs under -race: dispatch while others subscribe.
func TestConcurrentDispatch(t *testing.T) {
	b := New()
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = Subscribe(b, "m", i, func(context.Context, Saved) error { return nil })
		}()
		go func() {
			defer wg.Done()
			_ = Dispatch(context.Background(), b, Saved{i})
		}()
	}
	wg.Wait()
	if n := len(Subscribers[Saved](b)); n != 20 {
		t.Errorf("%d subscribers", n)
	}
}
