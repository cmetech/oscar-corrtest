package compiler

import (
	"strings"
	"testing"

	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/scenario"
)

var notifierRun = domain.Run{ID: "crt_000000000000000000000000NT", ShortToken: "000000NT"}

func TestCompileRefusesNotifierTargetLacks(t *testing.T) {
	_, err := Compile(notifierRun, scenario.Builtin("parent_child"), Capabilities{PipelineMode: "phase_b_dispatch", Notifiers: []string{"ops-webhook"}})
	if err == nil || !strings.Contains(err.Error(), `"email"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestCompileAcceptsKnownNotifierAndUnknownList(t *testing.T) {
	for _, notifiers := range [][]string{nil, {"email", "x"}} {
		if _, err := Compile(notifierRun, scenario.Builtin("parent_child"), Capabilities{PipelineMode: "phase_b_dispatch", Notifiers: notifiers}); err != nil {
			t.Fatalf("notifiers %v: %v", notifiers, err)
		}
	}
}
