package store

import (
	"context"
	"reflect"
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
	second := []catalog.Topic{{Key: "gen-19-1", SkillID: 19, Title: "Replaced", Level: 3, Minutes: 20}}
	if err := s.SaveGeneratedTopics(ctx, 19, "other", second); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GeneratedTopics(ctx, 19)
	if len(got) != 1 || got[0].Title != "Replaced" {
		t.Fatalf("after replace = %+v", got)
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
