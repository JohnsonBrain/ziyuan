package api

import (
	"fmt"
	"testing"
)

func TestDownloadHandlerSSEPerUserLimit(t *testing.T) {
	h := &DownloadHandler{ssePerUser: make(map[string]int)}

	for i := 0; i < maxSSEConnectionsPerUser; i++ {
		if !h.acquireSSESlot("u1") {
			t.Fatalf("expected slot %d for u1 to be granted", i)
		}
	}
	if h.acquireSSESlot("u1") {
		t.Fatalf("expected per-user cap of %d to be enforced", maxSSEConnectionsPerUser)
	}

	h.releaseSSESlot("u1")
	if !h.acquireSSESlot("u1") {
		t.Fatal("expected a slot to be available after release")
	}

	for i := 0; i < maxSSEConnectionsPerUser; i++ {
		h.releaseSSESlot("u1")
	}
	if _, ok := h.ssePerUser["u1"]; ok {
		t.Fatalf("expected per-user map entry to be cleared, got %v", h.ssePerUser)
	}
}

func TestDownloadHandlerSSEGlobalLimit(t *testing.T) {
	h := &DownloadHandler{ssePerUser: make(map[string]int)}

	users := maxSSEConnectionsGlobal / maxSSEConnectionsPerUser
	for u := 0; u < users; u++ {
		uid := fmt.Sprintf("u%d", u)
		for i := 0; i < maxSSEConnectionsPerUser; i++ {
			if !h.acquireSSESlot(uid) {
				t.Fatalf("unexpected rejection at user %d slot %d", u, i)
			}
		}
	}

	if h.acquireSSESlot("overflow") {
		t.Fatal("expected global cap to be enforced")
	}
}
