package errx

import (
	"errors"
	"testing"
)

func TestIsAs(t *testing.T) {
	err := NotFound("x")
	var target *Error
	if !errors.As(err, &target) {
		t.Fatal("As failed")
	}
	if !errors.Is(err, &Error{Kind: KindNotFound}) {
		t.Fatal("Is by kind failed")
	}
	if errors.Is(err, &Error{Kind: KindAuth}) {
		t.Fatal("wrong kind match")
	}
}

func TestNMPMapping(t *testing.T) {
	if got := Cancelled("c").NMP(); got.Code != -32000 || got.Retryable {
		t.Fatalf("cancelled mapping wrong: %+v", got)
	}
	if got := ContextOverflow("o").NMP(); got.DataKind != "provider" || got.Retryable {
		t.Fatalf("overflow mapping wrong: %+v", got)
	}
	if got := RateLimited("r").NMP(); got.Code != -32005 || !got.Retryable {
		t.Fatalf("ratelimited mapping wrong: %+v", got)
	}
}
