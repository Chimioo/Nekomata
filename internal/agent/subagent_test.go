package agent

import (
	"context"
	"testing"
)

func TestSubAgentReserved(t *testing.T) {
	var r SubRunner = ReservedSubRunner{}
	if _, err := r.StartSub(context.Background(), SubSpec{ParentThreadID: "p", Task: "t"}); err != ErrSubAgentReserved {
		t.Fatalf("must return reserved gate, got %v", err)
	}
}
