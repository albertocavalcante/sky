package skydap

import (
	"slices"
	"testing"
)

func TestTriggerArguments(t *testing.T) {
	for _, pair := range [][2]string{{"targets", "//:hello"}, {"build", "root//p:x"}, {"build", "//p:sub/x"}, {"targets", "//p:a=b+c"}, {"bxl", "//demo.bxl:main"}} {
		command, label := pair[0], pair[1]
		for _, flags := range [][]string{{"--isolation-dir", "demo"}, {"--isolation-dir=demo"}} {
			plan, err := planBuck2(command, label, flags)
			if err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{plan.attach, plan.trigger} {
				if args[0] != "--isolation-dir=demo" {
					t.Fatalf("wrong isolation: %q", args)
				}
			}
			if !slices.Contains(plan.attach, "debug-attach") || plan.trigger[1] != command || plan.trigger[len(plan.trigger)-1] != label {
				t.Fatalf("unexpected plan: %+v", plan)
			}
		}
	}
}

func TestTriggerRejectsAmbiguousCommands(t *testing.T) {
	for _, pair := range [][2]string{{"run", "//:a"}, {"bxl", "//:a"}, {"build", "@file"}, {"targets", "-h"}, {"targets", "//..."}, {"targets", "//a:b //a:c"}, {"build", "//:x\n"}, {"build", "//a/../b:c"}, {"targets", ""}, {"", "//:a"}} {
		if _, err := planBuck2(pair[0], pair[1], []string{"--isolation-dir=demo"}); err == nil {
			t.Errorf("accepted %q", pair)
		}
	}
	for _, flags := range [][]string{nil, {"--isolation-dir", ""}, {"--isolation-dir=demo", "--isolation-dir=other"}, {"@args"}, {"--isolation-dir=demo", "-c", "test.main=true"}} {
		if _, err := planBuck2("build", "//:ok", flags); err == nil {
			t.Errorf("accepted flags %q", flags)
		}
	}
}
