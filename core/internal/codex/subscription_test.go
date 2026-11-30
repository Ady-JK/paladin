package codex

import "testing"

func TestSubscriptionPreservesTurnBoundaryUntilPopped(t *testing.T) {
	sub := newSubscription(nil)
	defer sub.Close()
	if _, ok, closed := sub.Next(); ok || closed || sub.Done() {
		t.Fatal("an empty live subscription must remain readable")
	}
	for _, method := range []string{"turn/started", "item/updated", "turn/completed"} {
		sub.push(Inbound{Method: method})
	}
	for i := 0; i < 2; i++ {
		if in, ok, closed := sub.Peek(); !ok || closed || in.Method != "turn/started" {
			t.Fatalf("peek consumed the turn boundary: %+v, %v, %v", in, ok, closed)
		}
	}
	sub.Pop()
	sub.close()
	sub.push(Inbound{Method: "after-close"})
	for _, method := range []string{"item/updated", "turn/completed"} {
		if in, ok, closed := sub.Next(); !ok || closed || in.Method != method {
			t.Fatalf("draining %q: %+v, %v, %v", method, in, ok, closed)
		}
	}
	if _, ok, closed := sub.Peek(); ok || !closed || !sub.Done() {
		t.Fatal("closed subscription did not drain")
	}
	sub.Pop() // Popping an already drained subscription is harmless.
}

func TestSubscriptionCoalescesWakeupsWithoutBlockingProducer(t *testing.T) {
	sub := newSubscription(nil)
	defer sub.Close()
	for i := 0; i < 1000; i++ {
		sub.push(Inbound{Method: "update"})
	}
	select {
	case <-sub.Wake():
	default:
		t.Fatal("queue did not signal its consumer")
	}
	select {
	case <-sub.Wake():
		t.Fatal("wakeups should coalesce while the consumer drains the queue")
	default:
	}
	for i := 0; i < 1000; i++ {
		if _, ok, closed := sub.Next(); !ok || closed {
			t.Fatalf("queued message %d was dropped", i)
		}
	}
	sub.Close()
	select {
	case <-sub.Wake():
	default:
		t.Fatal("closing a subscription did not wake its consumer")
	}
}
