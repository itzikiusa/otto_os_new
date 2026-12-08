package channels

import "testing"

func TestBorrowedFactoryDirectoryUsesActualClientAndEndpoint(t *testing.T) {
	f := NewTransports(TransportOptions{SlackAPIBase: "http://127.0.0.1:1/private-fixture"})
	c := f.DirectoryClient()
	if c.base != f.o.SlackAPIBase || c.http != f.normal {
		t.Fatal("directory did not borrow actual factory")
	}
}
