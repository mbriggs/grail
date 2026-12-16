//go:build !unix

package job

import "testing"

func TestExecSupervisorUnsupported(t *testing.T) {
	s := ExecSupervisor{}
	for _, err := range []error{s.Run(t.Context(), nil), s.RunSQLite(t.Context(), nil), s.CheckSQLite(Dispatcher{}.Process("dispatch"))} {
		if err == nil || err.Error() != "job: ExecSupervisor requires Unix" {
			t.Fatalf("unexpected supervisor result: %v", err)
		}
	}
}
