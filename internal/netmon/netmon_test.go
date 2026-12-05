package netmon

import (
	"context"
	"testing"
	"time"
)

func TestSnapshotInterfacesReturnsLoopback(t *testing.T) {
	ifaces, err := SnapshotInterfaces()
	if err != nil {
		t.Fatalf("SnapshotInterfaces failed: %v", err)
	}
	if len(ifaces) == 0 {
		t.Fatal("expected at least one network interface")
	}
	foundLoopback := false
	for _, st := range ifaces {
		if st.IPv4 == "127.0.0.1" && st.Up {
			foundLoopback = true
			break
		}
	}
	if !foundLoopback {
		t.Fatalf("expected active 127.0.0.1 loopback interface in %+v", ifaces)
	}
}

func TestWatchLinkEventsCancelsCleanly(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := WatchLinkEvents(ctx, func(LinkEvent) {}); err != nil {
		t.Fatalf("WatchLinkEvents returned error: %v", err)
	}
}
