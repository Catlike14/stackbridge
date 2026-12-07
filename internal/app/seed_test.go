package app

import (
	"context"
	"testing"
)

func TestSeedIsIdempotent(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	first, err := s.Seed(ctx)
	if err != nil {
		t.Fatalf("Seed: %v", err)
	}
	second, err := s.Seed(ctx)
	if err != nil {
		t.Fatalf("Seed again: %v", err)
	}
	if first != second {
		t.Errorf("ids differ: %d vs %d", first, second)
	}
	ps, err := s.Store.Profiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 {
		t.Fatalf("profiles = %d, want 1", len(ps))
	}
	if ps[0].Name != demoProfileName || len(ps[0].Skills) != 7 || ps[0].Goal.Kind == "" {
		t.Errorf("unexpected demo profile: %+v", ps[0])
	}
	reqs, err := s.Store.Requirements(ctx, first)
	if err != nil || len(reqs) == 0 {
		t.Errorf("requirements = %v, %v", reqs, err)
	}
	if _, err := s.Store.LatestPath(ctx, first); err == nil {
		t.Error("Seed must not generate a path")
	}
}
