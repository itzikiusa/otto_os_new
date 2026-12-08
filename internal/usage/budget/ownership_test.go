package budget

import "testing"

func TestUsesStoreRequiresInitializedSameSelectedStateWithoutSpendRead(t *testing.T) {
	reader := &recordingTotals{}
	svc, store := fixture(t, reader)
	_, foreign := fixture(t, &recordingTotals{})
	if !svc.UsesStore(store) || svc.UsesStore(foreign) || svc.UsesStore(nil) {
		t.Fatal("incorrect selected state identity")
	}
	if (&Service{}).UsesStore(store) || (*Service)(nil).UsesStore(store) {
		t.Fatal("uninitialized budget accepted")
	}
	if reader.foreground != 0 || reader.strict != 0 || reader.background != 0 {
		t.Fatal("identity validation read spend", reader)
	}
}
