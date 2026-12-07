package store

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"testing"

	"github.com/Catlike14/stackbridge/internal/catalog"
)

func TestGeneratedTopicsStore(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	got, err := s.GeneratedTopics(ctx, 19)
	if err != nil || len(got) != 0 {
		t.Fatalf("empty = %v, %v", got, err)
	}
	first := []catalog.Topic{
		{Key: "gen-19-1", SkillID: 19, Title: "Data types", Level: 1, Minutes: 30, Resource: "https://redis.io/docs/"},
		{Key: "gen-19-2", SkillID: 19, Title: "Caching", Level: 2, Minutes: 45, Requires: []string{"gen-19-1"}},
	}
	if err := s.SaveGeneratedTopics(ctx, 19, "fake", first); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveGeneratedTopics(ctx, 20, "fake", first[:1]); err != nil {
		t.Fatal(err)
	}
	got, err = s.GeneratedTopics(ctx, 19)
	if err != nil || !reflect.DeepEqual(got, first) {
		t.Fatalf("round trip = %+v, %v", got, err)
	}
	// A second fill keeps the first winner and reports it.
	second := []catalog.Topic{{Key: "gen-19-aaaaaaaa", SkillID: 19, Title: "Replaced", Level: 3, Minutes: 20}}
	persisted, err := s.FillGeneratedTopics(ctx, 19, "other", second)
	if err != nil || !reflect.DeepEqual(persisted, first) {
		t.Fatalf("second fill = %+v, %v; want the first set", persisted, err)
	}
	if err := s.SaveGeneratedTopics(ctx, 19, "other", second); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GeneratedTopics(ctx, 19)
	if !reflect.DeepEqual(got, first) {
		t.Fatalf("after second save = %+v", got)
	}
	if err := s.DeleteGeneratedTopics(ctx, 19); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.GeneratedTopics(ctx, 19); len(got) != 0 {
		t.Fatalf("after delete = %+v", got)
	}
	if got, _ = s.GeneratedTopics(ctx, 20); len(got) != 1 {
		t.Fatalf("other skill touched: %+v", got)
	}
	if err := s.DeleteGeneratedTopics(ctx, 999); err != nil {
		t.Fatalf("deleting nothing: %v", err)
	}
}

func TestFillGeneratedTopicsConcurrent(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	const n = 8
	results := make([][]catalog.Topic, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			set := []catalog.Topic{
				{Key: fmt.Sprintf("gen-19-%08x", i), SkillID: 19, Title: fmt.Sprintf("Title %d", i), Level: 1, Minutes: 30},
				{Key: fmt.Sprintf("gen-19-%08x", i+100), SkillID: 19, Title: fmt.Sprintf("Other %d", i), Level: 2, Minutes: 30},
			}
			results[i], errs[i] = s.FillGeneratedTopics(ctx, 19, "p", set)
		}()
	}
	wg.Wait()
	stored, err := s.GeneratedTopics(ctx, 19)
	if err != nil || len(stored) != 2 {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
	for i := range n {
		if errs[i] != nil || !reflect.DeepEqual(results[i], stored) {
			t.Errorf("filler %d got %+v, %v; stored %+v", i, results[i], errs[i], stored)
		}
	}
}
