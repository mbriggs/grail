//go:build !unix

package job

import "testing"

func TestExecSupervisorUnsupported(t *testing.T) {
	err := (ExecSupervisor{}).Run(t.Context(), nil)
	if err == nil || err.Error() != "job: ExecSupervisor requires Unix" {
		t.Fatalf("unexpected supervisor result: %v", err)
	}
}
