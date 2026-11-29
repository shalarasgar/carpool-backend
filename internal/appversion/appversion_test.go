package appversion

import (
	"errors"
	"strings"
	"testing"
)

func TestPolicyFor(t *testing.T) {
	p := Policy{Platform: Android, MinBuild: 3, LatestBuild: 5}
	cases := map[int]Update{0: UpdateNone, -1: UpdateNone, 1: UpdateRequired, 2: UpdateRequired,
		3: UpdateOptional, 4: UpdateOptional, 5: UpdateNone, 9: UpdateNone}
	for build, want := range cases {
		if got := p.For(build); got != want {
			t.Errorf("build %d: %s, want %s", build, got, want)
		}
	}
	// An unset policy asks nothing of anyone.
	if got := (Policy{Platform: Android}).For(1); got != UpdateNone {
		t.Fatalf("unset policy: %s", got)
	}
}

func TestPolicyMessageFallsBackToTurkmen(t *testing.T) {
	p := Policy{MessageTK: "tk", MessageRU: "ru"}
	if p.Message("ru") != "ru" || p.Message("en") != "tk" || p.Message("tk") != "tk" {
		t.Fatalf("messages: %q %q %q", p.Message("ru"), p.Message("en"), p.Message("tk"))
	}
}

func TestPolicyNormalize(t *testing.T) {
	ok := Policy{Platform: Android, MinBuild: 2, LatestBuild: 3, StoreURL: " https://play.google.com/store/apps/details?id=x ",
		MessageRU: "  Обновите  "}
	if err := ok.Normalize(); err != nil {
		t.Fatal(err)
	}
	if ok.MessageRU != "Обновите" || strings.HasPrefix(ok.StoreURL, " ") {
		t.Fatalf("not trimmed: %+v", ok)
	}
	cases := []struct {
		p     Policy
		field string
	}{
		{Policy{Platform: "web"}, "platform"},
		{Policy{Platform: Android, LatestBuild: -1}, "latest_build"},
		{Policy{Platform: Android, MinBuild: 4, LatestBuild: 3}, "min_build"},
		{Policy{Platform: Android, StoreURL: "http://example.com"}, "store_url"},
		{Policy{Platform: Android, StoreURL: "javascript:alert(1)"}, "store_url"},
		{Policy{Platform: Android, MessageEN: strings.Repeat("x", MaxMessage+1)}, "message_en"},
	}
	for _, c := range cases {
		err := c.p.Normalize()
		var fe *FieldError
		if !errors.As(err, &fe) || fe.Field != c.field || !errors.Is(err, ErrValidation) {
			t.Errorf("%+v: err = %v, want field %s", c.p, err, c.field)
		}
	}
}
