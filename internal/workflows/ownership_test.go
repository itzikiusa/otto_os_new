package workflows

import "testing"

func TestWorkflowStoreUsesOnlyActualSelectedStoreIdentity(t *testing.T) {
	owner, selected := workflowDB(t)
	_, foreign := workflowDB(t)
	if !owner.UsesStore(selected) || owner.UsesStore(foreign) || owner.UsesStore(nil) {
		t.Fatal("workflow DAO accepted an unrelated borrowed profile")
	}
	var missing *Store
	if missing.UsesStore(selected) || missing.UsesStore(nil) {
		t.Fatal("nil workflow DAO claims ownership")
	}
}
