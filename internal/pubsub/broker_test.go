package pubsub

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCoalescingPreservesLatestUpdateAndTerminalEvents(t *testing.T) {
	broker := NewCoalescingBroker(func(event Event[int]) string {
		if event.Type == UpdatedEvent {
			return "message"
		}
		return ""
	})
	t.Cleanup(broker.Shutdown)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	events, overflow := broker.SubscribeWithOverflow(ctx)

	broker.Publish(CreatedEvent, 0)
	for i := 1; i <= 500; i++ {
		broker.Publish(UpdatedEvent, i)
	}
	broker.PublishMustDeliver(ctx, DeletedEvent, 501)

	var received []Event[int]
	for {
		select {
		case <-ctx.Done():
			t.Fatal("terminal event did not arrive")
		case <-overflow:
			t.Fatal("replaceable updates overflowed the subscription")
		case event := <-events:
			received = append(received, event)
			if event.Type == DeletedEvent {
				require.Equal(t, Event[int]{Type: CreatedEvent, Payload: 0}, received[0])
				require.Equal(t, Event[int]{Type: UpdatedEvent, Payload: 500}, received[len(received)-2])
				require.LessOrEqual(t, len(received), 4)
				return
			}
		}
	}
}
